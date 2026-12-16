package driver

import (
	"context"
	"time"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/openstack"
)

type fakeClient struct {
	resolvedCtx openstack.ResolvedContext

	createdKeyPairs  []string
	deletedKeyPairs  []string
	lastCreateOpts   openstack.CreateServerOptions
	createdServerID  string
	deletedServers   []string
	waitedDeletes    []string
	allocatedFIPs    []string
	allocatedFIPDesc string
	associatedFIPs   []string
	disassociatedFIP []string
	deletedFIPs      []string
	actions          []string

	serverStatus      string
	serverAddrs       map[string]any
	portFixedIPs      []string
	portNotFoundCount int
	orphanServer      *openstack.ServerInfo
	orphanServerUID   string
	orphanFIP         *openstack.FloatingIPInfo
	orphanFIPDesc     string
	waitedTargets     []string
	createSrvErr      error
	getServerErr      error
	findSrvErr        error
	findFIPErr        error
	waitErr           error
	allocFIPErr       error
	deleteSrvErr      error
	deleteFIPErr      error
}

func newFakeClient() *fakeClient {
	return &fakeClient{
		resolvedCtx: openstack.ResolvedContext{
			Region:       "ru-9",
			EndpointType: "public",
			ProjectID:    "proj-123",
		},
		createdServerID: "srv-1",
		serverStatus:    "ACTIVE",
		serverAddrs: map[string]any{
			"priv-net": []any{
				map[string]any{"addr": "10.10.0.5", "version": float64(4), "OS-EXT-IPS:type": "fixed"},
			},
		},
		portFixedIPs: []string{"10.10.0.5"},
	}
}

func (f *fakeClient) ResolvedContext() openstack.ResolvedContext {
	return f.resolvedCtx
}

func (f *fakeClient) ResolveFlavorID(_ context.Context, id, name string) (string, error) {
	if id != "" {
		return id, nil
	}
	return "flv-" + name, nil
}

func (f *fakeClient) ResolveImageID(_ context.Context, id, name string) (string, error) {
	if id != "" {
		return id, nil
	}
	return "img-" + name, nil
}

func (f *fakeClient) ResolveNetworkID(_ context.Context, id, name string) (string, error) {
	if id != "" {
		return id, nil
	}
	return "net-" + name, nil
}

func (f *fakeClient) CreateKeyPair(_ context.Context, name, _ string) error {
	f.createdKeyPairs = append(f.createdKeyPairs, name)
	return nil
}

func (f *fakeClient) DeleteKeyPair(_ context.Context, name string) error {
	f.deletedKeyPairs = append(f.deletedKeyPairs, name)
	return nil
}

func (f *fakeClient) CreateServer(_ context.Context, opts openstack.CreateServerOptions) (*openstack.ServerInfo, error) {
	f.lastCreateOpts = opts
	if f.createSrvErr != nil {
		return nil, f.createSrvErr
	}
	return &openstack.ServerInfo{ID: f.createdServerID, Status: "BUILD", Metadata: opts.Metadata}, nil
}

func (f *fakeClient) GetServer(_ context.Context, serverID string) (*openstack.ServerInfo, error) {
	if f.getServerErr != nil {
		return nil, f.getServerErr
	}
	return &openstack.ServerInfo{ID: serverID, Status: f.serverStatus, Addresses: f.serverAddrs}, nil
}

func (f *fakeClient) FindServerByMetadata(_ context.Context, _, key, value string) (*openstack.ServerInfo, error) {
	if f.findSrvErr != nil {
		return nil, f.findSrvErr
	}
	if f.orphanServer != nil {
		if f.orphanServerUID != "" && (key != metadataUIDKey || value != f.orphanServerUID) {
			return nil, openstack.ErrNotFound
		}
		return f.orphanServer, nil
	}
	return nil, openstack.ErrNotFound
}

func (f *fakeClient) WaitForServerStatus(_ context.Context, serverID, targetStatus string, _ time.Duration) (*openstack.ServerInfo, error) {
	f.waitedTargets = append(f.waitedTargets, targetStatus)
	if f.waitErr != nil {
		return nil, f.waitErr
	}
	return &openstack.ServerInfo{ID: serverID, Status: targetStatus, Addresses: f.serverAddrs}, nil
}

func (f *fakeClient) WaitForServerDeleted(_ context.Context, serverID string, _ time.Duration) error {
	f.waitedDeletes = append(f.waitedDeletes, serverID)
	return nil
}

func (f *fakeClient) DeleteServer(_ context.Context, serverID string) error {
	f.deletedServers = append(f.deletedServers, serverID)
	return f.deleteSrvErr
}

func (f *fakeClient) StartServer(_ context.Context, id string) error {
	f.actions = append(f.actions, "start:"+id)
	return nil
}

func (f *fakeClient) StopServer(_ context.Context, id string) error {
	f.actions = append(f.actions, "stop:"+id)
	return nil
}

func (f *fakeClient) UnpauseServer(_ context.Context, id string) error {
	f.actions = append(f.actions, "unpause:"+id)
	return nil
}

func (f *fakeClient) ResumeServer(_ context.Context, id string) error {
	f.actions = append(f.actions, "resume:"+id)
	return nil
}

func (f *fakeClient) UnshelveServer(_ context.Context, id string) error {
	f.actions = append(f.actions, "unshelve:"+id)
	return nil
}

func (f *fakeClient) RebootServer(_ context.Context, id string, _ bool) error {
	f.actions = append(f.actions, "reboot:"+id)
	return nil
}

func (f *fakeClient) GetServerPort(_ context.Context, _, _ string) (*openstack.PortInfo, error) {
	if f.portNotFoundCount > 0 {
		f.portNotFoundCount--
		return nil, openstack.ErrNotFound
	}
	return &openstack.PortInfo{ID: "port-1", FixedIPs: f.portFixedIPs}, nil
}

func (f *fakeClient) AllocateFloatingIP(_ context.Context, pool, portID, desc string) (*openstack.FloatingIPInfo, error) {
	if f.allocFIPErr != nil {
		return nil, f.allocFIPErr
	}
	f.allocatedFIPs = append(f.allocatedFIPs, pool+":"+portID)
	f.allocatedFIPDesc = desc
	return &openstack.FloatingIPInfo{ID: "fip-auto-1", IP: "198.51.100.10", PortID: portID}, nil
}

func (f *fakeClient) FindFloatingIPByDescription(_ context.Context, desc string) (*openstack.FloatingIPInfo, error) {
	if f.findFIPErr != nil {
		return nil, f.findFIPErr
	}
	if f.orphanFIP != nil {
		if f.orphanFIPDesc != "" && desc != f.orphanFIPDesc {
			return nil, openstack.ErrNotFound
		}
		return f.orphanFIP, nil
	}
	return nil, openstack.ErrNotFound
}

func (f *fakeClient) AssociateFloatingIP(_ context.Context, addr, portID string) (*openstack.FloatingIPInfo, error) {
	f.associatedFIPs = append(f.associatedFIPs, addr+":"+portID)
	return &openstack.FloatingIPInfo{ID: "fip-user-1", IP: "198.51.100.20", PortID: portID}, nil
}

func (f *fakeClient) DisassociateFloatingIP(_ context.Context, fipID, expectedPortID string) error {
	f.disassociatedFIP = append(f.disassociatedFIP, fipID+":"+expectedPortID)
	return nil
}

func (f *fakeClient) DeleteFloatingIP(_ context.Context, fipID string) error {
	f.deletedFIPs = append(f.deletedFIPs, fipID)
	return f.deleteFIPErr
}

type fakeOptions struct {
	strings map[string]string
	slices  map[string][]string
	ints    map[string]int
	bools   map[string]bool
}

func (o fakeOptions) String(k string) string        { return o.strings[k] }
func (o fakeOptions) StringSlice(k string) []string { return o.slices[k] }
func (o fakeOptions) Int(k string) int              { return o.ints[k] }
func (o fakeOptions) Bool(k string) bool            { return o.bools[k] }
