package openstack

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gophercloud/gophercloud/v2"
)

const (
	// MicroversionTags is the minimum Nova API microversion supporting server tags on create.
	MicroversionTags = "2.52"
	// MicroversionVolumeType is the minimum Nova API microversion supporting volume_type in BDM v2.
	MicroversionVolumeType = "2.67"
)

// Config holds authentication, TLS, and catalog endpoint settings for OpenStack.
type Config struct {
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
	ExpectedProjectID           string
	HTTPTimeout                 time.Duration
}

// ResolvedContext captures effective cloud coordinates discovered at authentication time.
type ResolvedContext struct {
	Region       string
	EndpointType string
	ProjectID    string
}

// CreateServerOptions describes parameters to launch a Nova server.
type CreateServerOptions struct {
	Name                string
	FlavorID            string
	ImageID             string
	VolumeID            string
	BootFromVolume      bool
	VolumeSize          int
	VolumeType          string
	DeleteOnTermination bool
	NetworkID           string
	SecurityGroups      []string
	KeyName             string
	AvailabilityZone    string
	UserData            []byte
	ConfigDrive         bool
	Tags                []string
	Metadata            map[string]string
	Microversion        string
}

// ServerInfo represents essential Nova server fields used by the driver.
type ServerInfo struct {
	ID        string
	Status    string
	Addresses map[string]any
	Metadata  map[string]string
}

// PortInfo describes a Neutron port attached to a server.
type PortInfo struct {
	ID       string
	FixedIPs []string
}

// FloatingIPInfo describes a Neutron floating IP resource.
type FloatingIPInfo struct {
	ID     string
	IP     string
	PortID string
}

// Client abstracts all OpenStack API operations required by the docker-machine driver.
type Client interface {
	ResolvedContext() ResolvedContext

	ResolveFlavorID(ctx context.Context, flavorID, flavorName string) (string, error)
	ResolveImageID(ctx context.Context, imageID, imageName string) (string, error)
	ResolveNetworkID(ctx context.Context, netID, netName string) (string, error)

	CreateKeyPair(ctx context.Context, name, publicKey string) error
	DeleteKeyPair(ctx context.Context, name string) error

	CreateServer(ctx context.Context, opts CreateServerOptions) (*ServerInfo, error)
	GetServer(ctx context.Context, serverID string) (*ServerInfo, error)
	FindServerByMetadata(ctx context.Context, name, key, value string) (*ServerInfo, error)
	WaitForServerStatus(ctx context.Context, serverID, targetStatus string, pollInterval time.Duration) (*ServerInfo, error)
	WaitForServerDeleted(ctx context.Context, serverID string, pollInterval time.Duration) error
	DeleteServer(ctx context.Context, serverID string) error
	StartServer(ctx context.Context, serverID string) error
	StopServer(ctx context.Context, serverID string) error
	UnpauseServer(ctx context.Context, serverID string) error
	ResumeServer(ctx context.Context, serverID string) error
	UnshelveServer(ctx context.Context, serverID string) error
	RebootServer(ctx context.Context, serverID string, hard bool) error

	GetServerPort(ctx context.Context, serverID, networkID string) (*PortInfo, error)
	AllocateFloatingIP(ctx context.Context, poolIDOrName, portID, description string) (*FloatingIPInfo, error)
	FindFloatingIPByDescription(ctx context.Context, description string) (*FloatingIPInfo, error)
	AssociateFloatingIP(ctx context.Context, fipIDOrAddress, portID string) (*FloatingIPInfo, error)
	DisassociateFloatingIP(ctx context.Context, fipID, expectedPortID string) error
	DeleteFloatingIP(ctx context.Context, fipID string) error
}

// ResolveAvailability converts an OpenStack interface/endpoint type string to gophercloud.Availability.
func ResolveAvailability(endpointType string) (gophercloud.Availability, error) {
	switch strings.ToLower(strings.TrimSpace(endpointType)) {
	case "", "public", "publicurl":
		return gophercloud.AvailabilityPublic, nil
	case "internal", "internalurl":
		return gophercloud.AvailabilityInternal, nil
	case "admin", "adminurl":
		return gophercloud.AvailabilityAdmin, nil
	default:
		return "", fmt.Errorf("invalid endpoint type %q: expected public, internal, or admin", endpointType)
	}
}

// NormalizeMicroversion validates and normalizes a Nova microversion string.
// Accepts "major.minor", "latest", "2.latest", or base "2"/"2.0" (normalized to "").
func NormalizeMicroversion(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "2" || v == "2.0" {
		return "", nil
	}
	if strings.EqualFold(v, "latest") || strings.EqualFold(v, "2.latest") {
		return "latest", nil
	}
	if _, _, err := ParseMicroversion(v); err != nil {
		return "", err
	}
	return v, nil
}

// ParseMicroversion validates and splits an OpenStack API microversion (major.minor).
func ParseMicroversion(v string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid microversion %q: expected major.minor, 2, or latest", v)
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major != 2 {
		return 0, 0, fmt.Errorf("invalid microversion major %q: expected 2", v)
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return 0, 0, fmt.Errorf("invalid microversion minor %q", v)
	}
	return major, minor, nil
}

// MaxMicroversion returns the highest non-empty microversion among the provided values.
func MaxMicroversion(versions ...string) (string, error) {
	var best string
	var bestMaj, bestMin int
	for _, raw := range versions {
		v, err := NormalizeMicroversion(raw)
		if err != nil {
			return "", err
		}
		if v == "" {
			continue
		}
		if v == "latest" {
			return "latest", nil
		}
		maj, min, err := ParseMicroversion(v)
		if err != nil {
			return "", err
		}
		if best == "" || maj > bestMaj || (maj == bestMaj && min > bestMin) {
			best = v
			bestMaj, bestMin = maj, min
		}
	}
	return best, nil
}
