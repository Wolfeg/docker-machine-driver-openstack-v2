package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/docker/machine/libmachine/state"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/openstack"
)

func TestJSONRoundTrip_CreateInspectRemove(t *testing.T) {
	fc := newFakeClient()
	d1 := newTestDriver(t, fc)
	d1.Cloud = "selectel"
	d1.FlavorName = "SL1.2-4096"
	d1.ImageName = "Ubuntu 24.04"
	d1.NetName = "priv-net"
	d1.FloatingIPPool = "external-network"

	if err := d1.Create(); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if d1.Region != "ru-9" || d1.EndpointType != "public" || d1.ResolvedProjectID != "proj-123" {
		t.Fatalf("expected resolved context saved, got region=%q endpoint=%q proj=%q",
			d1.Region, d1.EndpointType, d1.ResolvedProjectID)
	}
	if fc.allocatedFIPDesc != fipDescription(d1.MachineUID) {
		t.Fatalf("allocatedFIPDesc = %q, want %q", fc.allocatedFIPDesc, fipDescription(d1.MachineUID))
	}

	raw, err := json.Marshal(d1)
	if err != nil {
		t.Fatalf("marshal driver: %v", err)
	}

	// Simulate fresh docker-machine subprocess restoring Driver from config.json.
	d2 := NewDriver("", "")
	if err := json.Unmarshal(raw, d2); err != nil {
		t.Fatalf("unmarshal driver: %v", err)
	}
	d2.pollInterval = time.Millisecond
	d2.clientFactory = func(_ context.Context, cfg openstack.Config) (openstack.Client, error) {
		if cfg.ExpectedProjectID != "proj-123" || cfg.Region != "ru-9" {
			t.Fatalf("expected persisted project/region, got %+v", cfg)
		}
		return fc, nil
	}

	st, err := d2.GetState()
	if err != nil || st != state.Running {
		t.Fatalf("GetState after round-trip = (%v, %v), want (Running, nil)", st, err)
	}
	if err := d2.Remove(); err != nil {
		t.Fatalf("Remove after round-trip failed: %v", err)
	}
	if len(fc.deletedFIPs) != 1 || len(fc.deletedServers) != 1 || len(fc.waitedDeletes) != 1 || len(fc.deletedKeyPairs) != 1 {
		t.Fatalf("unexpected cleanup calls: fips=%v srvs=%v waitDel=%v kps=%v",
			fc.deletedFIPs, fc.deletedServers, fc.waitedDeletes, fc.deletedKeyPairs)
	}
}

func TestRemove_OrphanRecoveryByMachineUID(t *testing.T) {
	fc := newFakeClient()
	fc.orphanServer = &openstack.ServerInfo{ID: "srv-orphan"}
	fc.orphanServerUID = "deadbeef12345678"
	fc.orphanFIP = &openstack.FloatingIPInfo{ID: "fip-orphan", IP: "198.51.100.77"}
	fc.orphanFIPDesc = fipDescription("deadbeef12345678")

	// Simulate state saved before Create() was SIGKILLed: only MachineUID and config exist.
	d := newTestDriver(t, fc)
	d.MachineUID = "deadbeef12345678"
	d.FloatingIPPool = "external-network"

	if err := d.Remove(); err != nil {
		t.Fatalf("Remove orphan recovery failed: %v", err)
	}
	if len(fc.deletedFIPs) != 1 || fc.deletedFIPs[0] != "fip-orphan" {
		t.Fatalf("expected orphan FIP deleted, got %v", fc.deletedFIPs)
	}
	if len(fc.deletedServers) != 1 || fc.deletedServers[0] != "srv-orphan" {
		t.Fatalf("expected orphan server deleted, got %v", fc.deletedServers)
	}
	if len(fc.deletedKeyPairs) != 1 || fc.deletedKeyPairs[0] != "dm-deadbeef12345678" {
		t.Fatalf("expected deterministic keypair deleted, got %v", fc.deletedKeyPairs)
	}
}

func TestCreate_ExistingVolumeAndPortAddressLag(t *testing.T) {
	fc := newFakeClient()
	fc.serverAddrs = map[string]any{} // Simulate ACTIVE with delayed Nova addresses.
	fc.portNotFoundCount = 2          // Simulate 2x 404 before Neutron port appears.
	fc.portFixedIPs = []string{"10.20.0.9"}

	d := newTestDriver(t, fc)
	d.Cloud = "vkcloud"
	d.FlavorID = "flv-1"
	d.VolumeID = "vol-existing-1"
	d.NetID = "net-1"
	d.FloatingIPPool = "ext-net"
	d.UsePrivateIP = true

	if err := d.Create(); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if fc.lastCreateOpts.DeleteOnTermination {
		t.Fatal("existing VolumeID must have DeleteOnTermination=false")
	}
	if d.IPAddress != "10.20.0.9" {
		t.Fatalf("expected fallback private IP 10.20.0.9 from port, got %q", d.IPAddress)
	}
	if d.ServerPortID != "port-1" {
		t.Fatalf("expected ServerPortID=port-1, got %q", d.ServerPortID)
	}
}

func TestStart_StateSpecificActionsAndExpiredError(t *testing.T) {
	fc := newFakeClient()
	d := newTestDriver(t, fc)
	d.InstanceID = "srv-1"

	for _, tc := range []struct {
		status string
		want   string
	}{
		{"SHUTOFF", "start:srv-1"},
		{"PAUSED", "unpause:srv-1"},
		{"SUSPENDED", "resume:srv-1"},
		{"SHELVED_OFFLOADED", "unshelve:srv-1"},
	} {
		fc.actions = nil
		fc.serverStatus = tc.status
		if err := d.Start(); err != nil {
			t.Fatalf("Start from %s failed: %v", tc.status, err)
		}
		if len(fc.actions) != 1 || fc.actions[0] != tc.want {
			t.Fatalf("status %s: actions=%v, want [%s]", tc.status, fc.actions, tc.want)
		}
	}

	fc.serverStatus = "EXPIRED"
	if err := d.Start(); err == nil || !strings.Contains(err.Error(), "EXPIRED") {
		t.Fatalf("expected EXPIRED error on Start, got %v", err)
	}
}

func TestRemove_PartialFailureStillCleansAllAndChecksPortID(t *testing.T) {
	fc := newFakeClient()
	fc.deleteSrvErr = errors.New("nova temporary failure")

	d := newTestDriver(t, fc)
	d.InstanceID = "srv-1"
	d.ServerPortID = "port-1"
	d.FloatingIPID = "fip-user-1"
	d.AllocatedFloatingIP = false
	d.CreatedKeyPair = true
	d.KeyPairName = "dm-abc"

	if err := d.Remove(); err == nil {
		t.Fatal("expected error when DeleteServer fails")
	}
	if len(fc.disassociatedFIP) != 1 || fc.disassociatedFIP[0] != "fip-user-1:port-1" {
		t.Fatalf("expected disassociate with port guard, got %v", fc.disassociatedFIP)
	}
	if len(fc.deletedKeyPairs) != 1 || fc.deletedKeyPairs[0] != "dm-abc" {
		t.Fatalf("expected keypair cleanup to proceed despite server delete error, got %v", fc.deletedKeyPairs)
	}
	if d.InstanceID != "srv-1" {
		t.Fatalf("failed server ID should remain persisted for retry, got %q", d.InstanceID)
	}
}

func TestGetCreateFlags_UniqueAndValid(t *testing.T) {
	flags := NewDriver("vm", t.TempDir()).GetCreateFlags()
	seen := make(map[string]struct{}, len(flags))
	for _, f := range flags {
		name := f.String()
		if !strings.HasPrefix(name, "openstack-") {
			t.Fatalf("unexpected flag prefix: %q", name)
		}
		if _, dup := seen[name]; dup {
			t.Fatalf("duplicate flag: %q", name)
		}
		seen[name] = struct{}{}
	}
	if len(seen) != 47 {
		t.Fatalf("flag count = %d, want 47", len(seen))
	}
}

func TestRemove_OrphanDiscoveryErrorFailsRemoveAndCleansKnown(t *testing.T) {
	fc := newFakeClient()
	fc.findSrvErr = errors.New("nova 503 unavailable")
	fc.orphanFIP = &openstack.FloatingIPInfo{ID: "fip-orphan", IP: "198.51.100.88"}
	fc.orphanFIPDesc = fipDescription("abcd1234abcd1234")

	d := newTestDriver(t, fc)
	d.MachineUID = "abcd1234abcd1234"
	d.FloatingIPPool = "external-network"

	err := d.Remove()
	if err == nil || !strings.Contains(err.Error(), "discover orphaned instance") {
		t.Fatalf("expected orphan discovery error, got %v", err)
	}
	if len(fc.deletedFIPs) != 1 || fc.deletedFIPs[0] != "fip-orphan" {
		t.Fatalf("expected known orphan FIP to still be deleted, got %v", fc.deletedFIPs)
	}
	if len(fc.deletedKeyPairs) != 1 || fc.deletedKeyPairs[0] != "dm-abcd1234abcd1234" {
		t.Fatalf("expected keypair cleanup to proceed, got %v", fc.deletedKeyPairs)
	}
}

func TestCreate_TransientProbeRollsBackServerAndFIP(t *testing.T) {
	t.Run("CreateServer timeout probes and deletes orphan server", func(t *testing.T) {
		fc := newFakeClient()
		fc.createSrvErr = context.DeadlineExceeded
		fc.orphanServer = &openstack.ServerInfo{ID: "srv-created-before-timeout"}

		d := newTestDriver(t, fc)
		d.MachineUID = "1122334455667788"
		fc.orphanServerUID = d.MachineUID
		d.Cloud = "selectel"
		d.FlavorID = "flv-1"
		d.ImageID = "img-1"
		d.NetID = "net-1"

		if err := d.Create(); err == nil {
			t.Fatal("expected Create error on timeout")
		}
		if len(fc.deletedServers) != 1 || fc.deletedServers[0] != "srv-created-before-timeout" {
			t.Fatalf("expected probed server to be deleted on rollback, got %v", fc.deletedServers)
		}
		if len(fc.deletedKeyPairs) != 1 {
			t.Fatalf("expected keypair to be deleted on rollback, got %v", fc.deletedKeyPairs)
		}
	})

	t.Run("AllocateFloatingIP timeout probes and deletes orphan FIP", func(t *testing.T) {
		fc := newFakeClient()
		fc.allocFIPErr = context.DeadlineExceeded
		fc.orphanFIP = &openstack.FloatingIPInfo{ID: "fip-created-before-timeout", IP: "198.51.100.99"}

		d := newTestDriver(t, fc)
		d.MachineUID = "8877665544332211"
		fc.orphanFIPDesc = fipDescription(d.MachineUID)
		d.Cloud = "selectel"
		d.FlavorID = "flv-1"
		d.ImageID = "img-1"
		d.NetID = "net-1"
		d.FloatingIPPool = "ext-net"

		if err := d.Create(); err == nil {
			t.Fatal("expected Create error on FIP timeout")
		}
		if len(fc.deletedFIPs) != 1 || fc.deletedFIPs[0] != "fip-created-before-timeout" {
			t.Fatalf("expected probed FIP to be deleted on rollback, got %v", fc.deletedFIPs)
		}
		if len(fc.deletedServers) != 1 || fc.deletedServers[0] != "srv-1" {
			t.Fatalf("expected server to be deleted on rollback, got %v", fc.deletedServers)
		}
	})
}

func TestStopKillRestart_IdempotencyAndActions(t *testing.T) {
	fc := newFakeClient()
	d := newTestDriver(t, fc)
	d.InstanceID = "srv-1"

	// Active server -> Stop sends stop and waits SHUTOFF.
	fc.serverStatus = "ACTIVE"
	if err := d.Stop(); err != nil {
		t.Fatalf("Stop active failed: %v", err)
	}
	if len(fc.actions) != 1 || fc.actions[0] != "stop:srv-1" {
		t.Fatalf("Stop actions = %v, want [stop:srv-1]", fc.actions)
	}
	if len(fc.waitedTargets) != 1 || fc.waitedTargets[0] != "SHUTOFF" {
		t.Fatalf("Stop waited targets = %v, want [SHUTOFF]", fc.waitedTargets)
	}

	// Already SHUTOFF or EXPIRED -> Stop/Kill is a no-op.
	for _, st := range []string{"SHUTOFF", "EXPIRED"} {
		fc.actions = nil
		fc.waitedTargets = nil
		fc.serverStatus = st
		if err := d.Kill(); err != nil {
			t.Fatalf("Kill on %s failed: %v", st, err)
		}
		if len(fc.actions) != 0 {
			t.Fatalf("expected no-op Kill on %s, got actions %v", st, fc.actions)
		}
	}

	// Restart triggers reboot.
	fc.actions = nil
	if err := d.Restart(); err != nil {
		t.Fatalf("Restart failed: %v", err)
	}
	if len(fc.actions) != 1 || fc.actions[0] != "reboot:srv-1" {
		t.Fatalf("Restart actions = %v, want [reboot:srv-1]", fc.actions)
	}
}

func TestCreate_IPv6AddressAndGetURL(t *testing.T) {
	fc := newFakeClient()
	fc.serverAddrs = map[string]any{
		"priv-net": []any{
			map[string]any{"addr": "10.10.0.5", "version": float64(4), "OS-EXT-IPS:type": "fixed"},
			map[string]any{"addr": "2001:db8::5", "version": float64(6), "OS-EXT-IPS:type": "fixed"},
		},
	}

	d := newTestDriver(t, fc)
	d.Cloud = "vkcloud"
	d.FlavorID = "flv-1"
	d.ImageID = "img-1"
	d.NetName = "priv-net"
	d.IPVersion = 6

	if err := d.Create(); err != nil {
		t.Fatalf("Create IPv6 failed: %v", err)
	}
	if d.IPAddress != "2001:db8::5" {
		t.Fatalf("IPAddress = %q, want 2001:db8::5", d.IPAddress)
	}
	u, err := d.GetURL()
	if err != nil || u != "tcp://[2001:db8::5]:2376" {
		t.Fatalf("GetURL IPv6 = (%q, %v), want (tcp://[2001:db8::5]:2376, nil)", u, err)
	}
}
