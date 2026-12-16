package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/docker/machine/libmachine/drivers"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/openstack"
)

// SetConfigFromFlags populates driver settings from docker-machine CLI options.
func (d *Driver) SetConfigFromFlags(opts drivers.DriverOptions) error {
	d.Cloud = opts.String("openstack-cloud")
	d.AuthURL = opts.String("openstack-auth-url")
	d.Username = opts.String("openstack-username")
	d.UserID = opts.String("openstack-user-id")
	d.Password = opts.String("openstack-password")
	d.ApplicationCredentialID = opts.String("openstack-application-credential-id")
	d.ApplicationCredentialName = opts.String("openstack-application-credential-name")
	d.ApplicationCredentialSecret = opts.String("openstack-application-credential-secret")
	d.ProjectID = opts.String("openstack-project-id")
	d.ProjectName = opts.String("openstack-project-name")
	d.DomainID = opts.String("openstack-domain-id")
	d.DomainName = opts.String("openstack-domain-name")
	d.UserDomainID = opts.String("openstack-user-domain-id")
	d.UserDomainName = opts.String("openstack-user-domain-name")
	d.ProjectDomainID = opts.String("openstack-project-domain-id")
	d.ProjectDomainName = opts.String("openstack-project-domain-name")
	d.Region = opts.String("openstack-region")
	d.EndpointType = opts.String("openstack-endpoint-type")
	d.CACert = opts.String("openstack-cacert")
	d.Insecure = opts.Bool("openstack-insecure")

	d.FlavorID = opts.String("openstack-flavor-id")
	d.FlavorName = opts.String("openstack-flavor-name")
	d.ImageID = opts.String("openstack-image-id")
	d.ImageName = opts.String("openstack-image-name")
	d.VolumeID = opts.String("openstack-volume-id")
	d.BootFromVolume = opts.Bool("openstack-boot-from-volume")
	d.VolumeSize = opts.Int("openstack-volume-size")
	d.VolumeType = opts.String("openstack-volume-type")
	d.KeepVolumeOnTermination = opts.Bool("openstack-keep-volume-on-termination")
	d.AvailabilityZone = opts.String("openstack-availability-zone")
	d.SecurityGroups = splitCommaSlice(opts.StringSlice("openstack-sec-groups"))
	d.KeyPairName = opts.String("openstack-keypair-name")
	d.PrivateKeyFile = opts.String("openstack-private-key-file")
	d.UserDataFile = opts.String("openstack-user-data-file")
	d.ConfigDrive = opts.Bool("openstack-config-drive")
	d.Tags = splitCommaSlice(opts.StringSlice("openstack-tag"))
	d.ComputeMicroversion = opts.String("openstack-compute-microversion")
	d.ActiveTimeout = opts.Int("openstack-active-timeout")

	d.NetID = opts.String("openstack-net-id")
	d.NetName = opts.String("openstack-net-name")
	d.FloatingIPPool = opts.String("openstack-floatingip-pool")
	d.FloatingIP = opts.String("openstack-floatingip")
	d.IPVersion = opts.Int("openstack-ip-version")
	d.UsePrivateIP = opts.Bool("openstack-use-private-ip")

	meta, err := parseMetadata(opts.StringSlice("openstack-metadata"))
	if err != nil {
		return err
	}
	d.Metadata = meta

	d.SSHUser = opts.String("openstack-ssh-user")
	d.SSHPort = opts.Int("openstack-ssh-port")
	d.SetSwarmConfigFromFlags(opts)

	if d.CACert != "" {
		abs, err := filepath.Abs(d.CACert)
		if err != nil {
			return fmt.Errorf("resolve CA certificate path %q: %w", d.CACert, err)
		}
		d.CACert = abs
	}

	if d.MachineUID == "" {
		uid, err := randomHex(8)
		if err != nil {
			return err
		}
		d.MachineUID = uid
	}

	return d.validateConfig()
}

// PreCreateCheck verifies driver configuration before provisioning cloud resources.
func (d *Driver) PreCreateCheck() error {
	return d.validateConfig()
}

func (d *Driver) validateConfig() error {
	if d.Cloud == "" && d.AuthURL == "" {
		return fmt.Errorf("either --openstack-cloud or --openstack-auth-url must be specified")
	}
	if _, err := openstack.ResolveAvailability(d.EndpointType); err != nil {
		return err
	}
	if d.ComputeMicroversion != "" {
		if _, err := openstack.NormalizeMicroversion(d.ComputeMicroversion); err != nil {
			return err
		}
	}
	if d.FlavorID == "" && d.FlavorName == "" {
		return fmt.Errorf("either --openstack-flavor-id or --openstack-flavor-name must be specified")
	}

	switch {
	case d.VolumeID != "":
		if d.BootFromVolume {
			return fmt.Errorf("--openstack-volume-id and --openstack-boot-from-volume cannot be used together")
		}
		if d.ImageID != "" || d.ImageName != "" {
			return fmt.Errorf("--openstack-volume-id cannot be combined with --openstack-image-id or --openstack-image-name")
		}
		if d.VolumeSize > 0 || d.VolumeType != "" || d.KeepVolumeOnTermination {
			return fmt.Errorf("--openstack-volume-size, --openstack-volume-type, and --openstack-keep-volume-on-termination are only valid with --openstack-boot-from-volume")
		}
	case d.BootFromVolume:
		if d.ImageID == "" && d.ImageName == "" {
			return fmt.Errorf("--openstack-boot-from-volume requires --openstack-image-id or --openstack-image-name")
		}
		if d.VolumeSize <= 0 {
			return fmt.Errorf("--openstack-boot-from-volume requires --openstack-volume-size > 0")
		}
	default:
		if d.ImageID == "" && d.ImageName == "" {
			return fmt.Errorf("either --openstack-image-id, --openstack-image-name, or --openstack-volume-id must be specified")
		}
		if d.VolumeSize > 0 || d.VolumeType != "" || d.KeepVolumeOnTermination {
			return fmt.Errorf("--openstack-volume-size, --openstack-volume-type, and --openstack-keep-volume-on-termination require --openstack-boot-from-volume")
		}
	}

	if d.NetID == "" && d.NetName == "" {
		return fmt.Errorf("either --openstack-net-id or --openstack-net-name must be specified")
	}
	if d.FloatingIPPool != "" && d.FloatingIP != "" {
		return fmt.Errorf("--openstack-floatingip-pool and --openstack-floatingip cannot be used together")
	}
	if d.IPVersion != 4 && d.IPVersion != 6 {
		return fmt.Errorf("invalid --openstack-ip-version %d: expected 4 or 6", d.IPVersion)
	}
	if d.ActiveTimeout <= 0 {
		return fmt.Errorf("--openstack-active-timeout must be greater than 0")
	}
	if d.SSHPort < 1 || d.SSHPort > 65535 {
		return fmt.Errorf("invalid --openstack-ssh-port %d: expected 1..65535", d.SSHPort)
	}
	if strings.TrimSpace(d.SSHUser) == "" {
		return fmt.Errorf("--openstack-ssh-user must not be empty")
	}

	if d.KeyPairName != "" && d.PrivateKeyFile == "" {
		return fmt.Errorf("--openstack-keypair-name requires --openstack-private-key-file")
	}
	if d.KeyPairName == "" && d.PrivateKeyFile != "" {
		return fmt.Errorf("--openstack-private-key-file requires --openstack-keypair-name")
	}
	if d.PrivateKeyFile != "" {
		if err := checkReadableFile(d.PrivateKeyFile, "private key"); err != nil {
			return err
		}
	}
	if d.UserDataFile != "" {
		if err := checkReadableFile(d.UserDataFile, "user-data"); err != nil {
			return err
		}
	}
	if d.CACert != "" {
		if err := checkReadableFile(d.CACert, "CA certificate"); err != nil {
			return err
		}
	}

	return nil
}

func checkReadableFile(path, label string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s file %q: %w", label, path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s path %q is a directory", label, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%s file %q is not readable: %w", label, path, err)
	}
	_ = f.Close()
	return nil
}

func splitCommaSlice(in []string) []string {
	var out []string
	for _, item := range in {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}
