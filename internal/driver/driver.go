package driver

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/docker/machine/libmachine/drivers"
	"github.com/docker/machine/libmachine/state"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/openstack"
)

const (
	driverName           = "openstack-v2"
	defaultActiveTimeout = 300
	defaultIPVersion     = 4
	defaultDockerPort    = 2376
	defaultPollInterval  = 2 * time.Second
	defaultOpTimeout     = 60 * time.Second
	defaultDeleteWait    = 30 * time.Second
	defaultIPResolveWait = 30 * time.Second

	metadataUIDKey       = "docker-machine-uid"
	fipDescriptionPrefix = "docker-machine-uid:"
)

// ClientFactory builds an OpenStack Client from Config.
type ClientFactory func(ctx context.Context, cfg openstack.Config) (openstack.Client, error)

var _ drivers.Driver = (*Driver)(nil)

// Driver implements the docker-machine Driver interface for OpenStack using gophercloud/v2.
type Driver struct {
	*drivers.BaseDriver

	// Authentication & clouds.yaml settings.
	Cloud                       string
	AuthURL                     string
	Username                    string
	UserID                      string
	Password                    string
	ApplicationCredentialID     string
	ApplicationCredentialName   string
	ApplicationCredentialSecret string
	ProjectID                   string
	ProjectName                 string
	DomainID                    string
	DomainName                  string
	UserDomainID                string
	UserDomainName              string
	ProjectDomainID             string
	ProjectDomainName           string
	Region                      string
	EndpointType                string
	CACert                      string
	Insecure                    bool

	// Compute & storage settings.
	FlavorID                string
	FlavorName              string
	ImageID                 string
	ImageName               string
	VolumeID                string
	BootFromVolume          bool
	VolumeSize              int
	VolumeType              string
	KeepVolumeOnTermination bool
	AvailabilityZone        string
	SecurityGroups          []string
	KeyPairName             string
	PrivateKeyFile          string
	UserDataFile            string
	ConfigDrive             bool
	Tags                    []string
	Metadata                map[string]string
	ComputeMicroversion     string
	ActiveTimeout           int

	// Networking settings.
	NetID          string
	NetName        string
	FloatingIPPool string
	FloatingIP     string
	IPVersion      int
	UsePrivateIP   bool

	// Provisioned resource state persisted in machine config.json.
	MachineUID                 string
	ResolvedProjectID          string
	InstanceID                 string
	ServerPortID               string
	CreatedKeyPair             bool
	FloatingIPID               string
	AllocatedFloatingIP        bool
	AllocatedFloatingIPAddress string

	clientMu      sync.Mutex
	client        openstack.Client
	clientFactory ClientFactory
	pollInterval  time.Duration
}

// NewDriver constructs a new OpenStack v2 driver with sensible defaults.
func NewDriver(hostName, storePath string) *Driver {
	return &Driver{
		BaseDriver: &drivers.BaseDriver{
			SSHUser:     drivers.DefaultSSHUser,
			SSHPort:     drivers.DefaultSSHPort,
			MachineName: hostName,
			StorePath:   storePath,
		},
		ActiveTimeout: defaultActiveTimeout,
		IPVersion:     defaultIPVersion,
		clientFactory: defaultClientFactory,
		pollInterval:  defaultPollInterval,
	}
}

func defaultClientFactory(ctx context.Context, cfg openstack.Config) (openstack.Client, error) {
	return openstack.NewClient(ctx, cfg)
}

// DriverName returns the name of this external docker-machine driver.
func (d *Driver) DriverName() string {
	return driverName
}

// GetSSHHostname returns the address used for SSH connections.
func (d *Driver) GetSSHHostname() (string, error) {
	return d.GetIP()
}

// GetURL returns the Docker daemon TCP URL for this host.
func (d *Driver) GetURL() (string, error) {
	if err := drivers.MustBeRunning(d); err != nil {
		return "", err
	}
	ip, err := d.GetIP()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("tcp://%s", net.JoinHostPort(ip, strconv.Itoa(defaultDockerPort))), nil
}

// GetIP returns the cached IP address or refreshes it from Nova if missing.
func (d *Driver) GetIP() (string, error) {
	if d.IPAddress != "" {
		return d.IPAddress, nil
	}
	if d.InstanceID == "" {
		return "", fmt.Errorf("instance ID is not set")
	}

	ctx, cancel := d.opContext()
	defer cancel()

	client, err := d.getClient(ctx)
	if err != nil {
		return "", err
	}
	srv, err := client.GetServer(ctx, d.InstanceID)
	if err != nil {
		return "", err
	}

	ip, err := openstack.ExtractServerIP(srv.Addresses, d.NetName, d.IPVersion, d.UsePrivateIP)
	if err != nil {
		return "", err
	}
	d.IPAddress = ip
	return d.IPAddress, nil
}

func (d *Driver) getClient(ctx context.Context) (openstack.Client, error) {
	d.clientMu.Lock()
	defer d.clientMu.Unlock()

	if d.client != nil {
		return d.client, nil
	}
	factory := d.clientFactory
	if factory == nil {
		factory = defaultClientFactory
	}

	c, err := factory(ctx, d.openstackConfig())
	if err != nil {
		return nil, err
	}
	d.client = c
	return c, nil
}

func (d *Driver) openstackConfig() openstack.Config {
	return openstack.Config{
		Cloud:                       d.Cloud,
		AuthURL:                     d.AuthURL,
		Username:                    d.Username,
		UserID:                      d.UserID,
		Password:                    d.Password,
		ApplicationCredentialID:     d.ApplicationCredentialID,
		ApplicationCredentialName:   d.ApplicationCredentialName,
		ApplicationCredentialSecret: d.ApplicationCredentialSecret,
		ProjectID:                   d.ProjectID,
		ProjectName:                 d.ProjectName,
		DomainID:                    d.DomainID,
		DomainName:                  d.DomainName,
		UserDomainID:                d.UserDomainID,
		UserDomainName:              d.UserDomainName,
		ProjectDomainID:             d.ProjectDomainID,
		ProjectDomainName:           d.ProjectDomainName,
		Region:                      d.Region,
		EndpointType:                d.EndpointType,
		CACert:                      d.CACert,
		Insecure:                    d.Insecure,
		ExpectedProjectID:           d.ResolvedProjectID,
	}
}

func (d *Driver) opContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), defaultOpTimeout)
}

func (d *Driver) activeContext() (context.Context, context.CancelFunc) {
	timeout := d.ActiveTimeout
	if timeout <= 0 {
		timeout = defaultActiveTimeout
	}
	return context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
}

func mapServerStatus(status string) state.State {
	switch status {
	case "ACTIVE":
		return state.Running
	case "BUILD", "REBUILD", "MIGRATING", "RESIZE", "VERIFY_RESIZE", "REVERT_RESIZE", "HARD_REBOOT", "REBOOT":
		return state.Starting
	case "PAUSED":
		return state.Paused
	case "SHUTOFF", "STOPPED", "SUSPENDED", "SHELVED", "SHELVED_OFFLOADED", "EXPIRED":
		return state.Stopped
	case "ERROR":
		return state.Error
	case "DELETED", "SOFT_DELETED":
		return state.None
	default:
		return state.Error
	}
}

func managedKeyPairName(uid string) string {
	return "dm-" + uid
}

func fipDescription(uid string) string {
	return fipDescriptionPrefix + uid
}
