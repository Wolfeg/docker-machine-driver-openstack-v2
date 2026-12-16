package driver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/docker/machine/libmachine/state"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/openstack"
)

func newTestDriver(t *testing.T, fc *fakeClient) *Driver {
	t.Helper()
	d := NewDriver("runner-test", t.TempDir())
	d.pollInterval = time.Millisecond
	d.clientFactory = func(_ context.Context, _ openstack.Config) (openstack.Client, error) {
		return fc, nil
	}
	return d
}

func TestSetConfigFromFlags_Validation(t *testing.T) {
	base := func() fakeOptions {
		return fakeOptions{
			strings: map[string]string{
				"openstack-cloud":       "selectel",
				"openstack-flavor-name": "SL1.2-4096",
				"openstack-image-name":  "Ubuntu 24.04",
				"openstack-net-name":    "priv-net",
				"openstack-ssh-user":    "ubuntu",
			},
			ints: map[string]int{
				"openstack-ip-version":     4,
				"openstack-active-timeout": 120,
				"openstack-ssh-port":       22,
			},
			slices: map[string][]string{},
			bools:  map[string]bool{},
		}
	}

	d := NewDriver("vm1", t.TempDir())
	if err := d.SetConfigFromFlags(base()); err != nil {
		t.Fatalf("expected valid config, got: %v", err)
	}

	// Boot-from-volume requires volume size > 0.
	bfvMissingSize := base()
	bfvMissingSize.bools["openstack-boot-from-volume"] = true
	if err := NewDriver("vm2", t.TempDir()).SetConfigFromFlags(bfvMissingSize); err == nil {
		t.Fatal("expected error when boot-from-volume has no volume-size")
	}

	// Floating IP pool and pre-existing Floating IP are mutually exclusive.
	fipConflict := base()
	fipConflict.strings["openstack-floatingip-pool"] = "ext-net"
	fipConflict.strings["openstack-floatingip"] = "198.51.100.1"
	if err := NewDriver("vm3", t.TempDir()).SetConfigFromFlags(fipConflict); err == nil {
		t.Fatal("expected error when both floatingip-pool and floatingip are set")
	}

	// Metadata must be key=value.
	badMeta := base()
	badMeta.slices["openstack-metadata"] = []string{"broken-entry"}
	if err := NewDriver("vm4", t.TempDir()).SetConfigFromFlags(badMeta); err == nil {
		t.Fatal("expected error for invalid metadata format")
	}

	// Volume size without boot-from-volume must fail explicitly.
	orphanVolSize := base()
	orphanVolSize.ints["openstack-volume-size"] = 20
	if err := NewDriver("vm5", t.TempDir()).SetConfigFromFlags(orphanVolSize); err == nil {
		t.Fatal("expected error when volume-size is set without boot-from-volume")
	}
}

func TestCreateAndRemove_BootFromVolumeTagsAndAutoFIP(t *testing.T) {
	fc := newFakeClient()
	d := newTestDriver(t, fc)
	d.Cloud = "selectel"
	d.FlavorName = "SL1.2-4096"
	d.ImageName = "Ubuntu 24.04"
	d.BootFromVolume = true
	d.VolumeSize = 30
	d.VolumeType = "fast.ru-9a"
	d.NetName = "priv-net"
	d.FloatingIPPool = "external-network"
	d.Tags = []string{"preemptible"}
	d.Metadata = map[string]string{"env": "ci"}
	d.ComputeMicroversion = "2.72"

	if err := d.Create(); err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if d.IPAddress != "198.51.100.10" {
		t.Fatalf("IPAddress = %q, want 198.51.100.10", d.IPAddress)
	}
	if !d.AllocatedFloatingIP || d.FloatingIPID != "fip-auto-1" {
		t.Fatalf("expected allocated FIP state, got id=%q allocated=%v", d.FloatingIPID, d.AllocatedFloatingIP)
	}
	if !fc.lastCreateOpts.BootFromVolume || !fc.lastCreateOpts.DeleteOnTermination || fc.lastCreateOpts.VolumeSize != 30 {
		t.Fatalf("unexpected BFV create opts: %+v", fc.lastCreateOpts)
	}
	if len(fc.lastCreateOpts.Tags) != 1 || fc.lastCreateOpts.Tags[0] != "preemptible" || fc.lastCreateOpts.Microversion != "2.72" {
		t.Fatalf("unexpected tags/microversion: %+v", fc.lastCreateOpts)
	}

	if err := d.Remove(); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if len(fc.deletedFIPs) != 1 || fc.deletedFIPs[0] != "fip-auto-1" {
		t.Fatalf("expected allocated FIP to be deleted, got %v", fc.deletedFIPs)
	}
	if len(fc.deletedServers) != 1 || fc.deletedServers[0] != "srv-1" {
		t.Fatalf("expected server to be deleted, got %v", fc.deletedServers)
	}
	if len(fc.deletedKeyPairs) != 1 {
		t.Fatalf("expected driver-created keypair to be deleted, got %v", fc.deletedKeyPairs)
	}
}

func TestCreateAndRemove_PrivateOnlyAndExistingResources(t *testing.T) {
	fc := newFakeClient()
	d := newTestDriver(t, fc)
	privKeyPath := filepath.Join(t.TempDir(), "user_id_rsa")
	if err := os.WriteFile(privKeyPath, []byte("PRIVATE KEY DATA"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	d.Cloud = "vkcloud"
	d.FlavorID = "flv-1"
	d.ImageID = "img-1"
	d.NetName = "priv-net"
	d.FloatingIP = "198.51.100.20"
	d.UsePrivateIP = true
	d.KeyPairName = "existing-kp"
	d.PrivateKeyFile = privKeyPath

	if err := d.Create(); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if d.IPAddress != "10.10.0.5" {
		t.Fatalf("expected private IP 10.10.0.5 when UsePrivateIP=true, got %q", d.IPAddress)
	}

	if err := d.Remove(); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if len(fc.deletedFIPs) != 0 || len(fc.disassociatedFIP) != 1 {
		t.Fatalf("expected pre-existing FIP to be disassociated only: deleted=%v disassociated=%v", fc.deletedFIPs, fc.disassociatedFIP)
	}
	if len(fc.deletedKeyPairs) != 0 {
		t.Fatalf("expected pre-existing keypair not to be deleted, got %v", fc.deletedKeyPairs)
	}
}

func TestCreate_RollbackOnFailure(t *testing.T) {
	fc := newFakeClient()
	fc.allocFIPErr = errors.New("quota exceeded")

	d := newTestDriver(t, fc)
	d.Cloud = "selectel"
	d.FlavorID = "flv-1"
	d.ImageID = "img-1"
	d.NetID = "net-1"
	d.FloatingIPPool = "ext-net"

	if err := d.Create(); err == nil {
		t.Fatal("expected Create error on FIP quota failure")
	}
	if len(fc.deletedServers) != 1 || fc.deletedServers[0] != "srv-1" {
		t.Fatalf("expected rollback to delete server, got %v", fc.deletedServers)
	}
	if len(fc.deletedKeyPairs) != 1 {
		t.Fatalf("expected rollback to delete keypair, got %v", fc.deletedKeyPairs)
	}
}

func TestGetState_StatusesAndNotFound(t *testing.T) {
	fc := newFakeClient()
	d := newTestDriver(t, fc)
	d.InstanceID = "srv-1"

	cases := []struct {
		nova string
		want state.State
	}{
		{"ACTIVE", state.Running},
		{"BUILD", state.Starting},
		{"SHUTOFF", state.Stopped},
		{"EXPIRED", state.Stopped},
		{"ERROR", state.Error},
		{"DELETED", state.None},
	}
	for _, tc := range cases {
		fc.serverStatus = tc.nova
		got, err := d.GetState()
		if err != nil || got != tc.want {
			t.Fatalf("status %s: got (%v, %v), want (%v, nil)", tc.nova, got, err, tc.want)
		}
	}

	fc.getServerErr = openstack.ErrNotFound
	got, err := d.GetState()
	if err != nil || got != state.None {
		t.Fatalf("404 GetState = (%v, %v), want (None, nil)", got, err)
	}
}

func TestCreate_PrivateNetworkOnlyAndGetURL(t *testing.T) {
	fc := newFakeClient()
	d := newTestDriver(t, fc)
	d.Cloud = "vkcloud"
	d.FlavorID = "flv-1"
	d.ImageID = "img-1"
	d.NetName = "priv-net"

	if err := d.Create(); err != nil {
		t.Fatalf("Create private-only failed: %v", err)
	}
	if d.IPAddress != "10.10.0.5" {
		t.Fatalf("IPAddress = %q, want 10.10.0.5", d.IPAddress)
	}
	if len(fc.allocatedFIPs) != 0 || len(fc.associatedFIPs) != 0 {
		t.Fatalf("expected no FIP calls, got alloc=%v assoc=%v", fc.allocatedFIPs, fc.associatedFIPs)
	}

	u, err := d.GetURL()
	if err != nil || u != "tcp://10.10.0.5:2376" {
		t.Fatalf("GetURL = (%q, %v), want (tcp://10.10.0.5:2376, nil)", u, err)
	}
}

func TestRemove_NoResourcesSkipsAuthAndStartStopRequireInstance(t *testing.T) {
	d := NewDriver("empty-vm", t.TempDir())
	d.clientFactory = func(_ context.Context, _ openstack.Config) (openstack.Client, error) {
		return nil, errors.New("should not authenticate when nothing was created")
	}

	if err := d.Remove(); err != nil {
		t.Fatalf("Remove on empty driver failed: %v", err)
	}
	if err := d.Start(); err == nil {
		t.Fatal("expected error calling Start without InstanceID")
	}
	if err := d.Stop(); err == nil {
		t.Fatal("expected error calling Stop without InstanceID")
	}
}
