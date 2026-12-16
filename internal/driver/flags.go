package driver

import (
	"fmt"
	"strings"

	"github.com/docker/machine/libmachine/drivers"
	"github.com/docker/machine/libmachine/mcnflag"
)

// GetCreateFlags registers all --openstack-* CLI flags and OS_* environment defaults.
func (d *Driver) GetCreateFlags() []mcnflag.Flag {
	return []mcnflag.Flag{
		mcnflag.StringFlag{
			EnvVar: "OS_CLOUD",
			Name:   "openstack-cloud",
			Usage:  "OpenStack cloud name from clouds.yaml",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_AUTH_URL",
			Name:   "openstack-auth-url",
			Usage:  "OpenStack Keystone v3 authentication URL",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_USERNAME",
			Name:   "openstack-username",
			Usage:  "OpenStack username",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_USER_ID",
			Name:   "openstack-user-id",
			Usage:  "OpenStack user ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_PASSWORD",
			Name:   "openstack-password",
			Usage:  "OpenStack password",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_APPLICATION_CREDENTIAL_ID",
			Name:   "openstack-application-credential-id",
			Usage:  "OpenStack Application Credential ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_APPLICATION_CREDENTIAL_NAME",
			Name:   "openstack-application-credential-name",
			Usage:  "OpenStack Application Credential name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_APPLICATION_CREDENTIAL_SECRET",
			Name:   "openstack-application-credential-secret",
			Usage:  "OpenStack Application Credential secret",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_PROJECT_ID",
			Name:   "openstack-project-id",
			Usage:  "OpenStack project (tenant) ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_PROJECT_NAME",
			Name:   "openstack-project-name",
			Usage:  "OpenStack project (tenant) name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_DOMAIN_ID",
			Name:   "openstack-domain-id",
			Usage:  "OpenStack domain ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_DOMAIN_NAME",
			Name:   "openstack-domain-name",
			Usage:  "OpenStack domain name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_USER_DOMAIN_ID",
			Name:   "openstack-user-domain-id",
			Usage:  "OpenStack user domain ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_USER_DOMAIN_NAME",
			Name:   "openstack-user-domain-name",
			Usage:  "OpenStack user domain name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_PROJECT_DOMAIN_ID",
			Name:   "openstack-project-domain-id",
			Usage:  "OpenStack project domain ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_PROJECT_DOMAIN_NAME",
			Name:   "openstack-project-domain-name",
			Usage:  "OpenStack project domain name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_REGION_NAME",
			Name:   "openstack-region",
			Usage:  "OpenStack region name or region_id",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_INTERFACE",
			Name:   "openstack-endpoint-type",
			Usage:  "OpenStack catalog interface: public, internal, or admin",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_CACERT",
			Name:   "openstack-cacert",
			Usage:  "Path to custom CA certificate bundle for OpenStack API",
		},
		mcnflag.BoolFlag{
			EnvVar: "OS_INSECURE",
			Name:   "openstack-insecure",
			Usage:  "Disable TLS certificate verification for OpenStack API",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_FLAVOR_ID",
			Name:   "openstack-flavor-id",
			Usage:  "OpenStack flavor ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_FLAVOR_NAME",
			Name:   "openstack-flavor-name",
			Usage:  "OpenStack flavor name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_IMAGE_ID",
			Name:   "openstack-image-id",
			Usage:  "OpenStack Glance v2 image ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_IMAGE_NAME",
			Name:   "openstack-image-name",
			Usage:  "OpenStack Glance v2 image name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_VOLUME_ID",
			Name:   "openstack-volume-id",
			Usage:  "Existing Cinder volume ID to boot from",
		},
		mcnflag.BoolFlag{
			EnvVar: "OS_BOOT_FROM_VOLUME",
			Name:   "openstack-boot-from-volume",
			Usage:  "Create a Cinder boot volume from image instead of using local flavor disk",
		},
		mcnflag.IntFlag{
			EnvVar: "OS_VOLUME_SIZE",
			Name:   "openstack-volume-size",
			Usage:  "Cinder boot volume size in GiB (used with --openstack-boot-from-volume)",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_VOLUME_TYPE",
			Name:   "openstack-volume-type",
			Usage:  "Cinder boot volume type (requires Nova microversion >= 2.67, auto-raised)",
		},
		mcnflag.BoolFlag{
			EnvVar: "OS_KEEP_VOLUME_ON_TERMINATION",
			Name:   "openstack-keep-volume-on-termination",
			Usage:  "Preserve newly created boot volume when the server is deleted",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_NETWORK_ID",
			Name:   "openstack-net-id",
			Usage:  "OpenStack Neutron network ID",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_NETWORK_NAME",
			Name:   "openstack-net-name",
			Usage:  "OpenStack Neutron network name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_FLOATINGIP_POOL",
			Name:   "openstack-floatingip-pool",
			Usage:  "External network name or ID to allocate a Floating IP from (auto-deleted on rm)",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_FLOATINGIP",
			Name:   "openstack-floatingip",
			Usage:  "Pre-existing Floating IP address or ID to attach (disassociated, not deleted on rm)",
		},
		mcnflag.IntFlag{
			EnvVar: "OS_IP_VERSION",
			Name:   "openstack-ip-version",
			Usage:  "IP version to use for machine access (4 or 6)",
			Value:  defaultIPVersion,
		},
		mcnflag.BoolFlag{
			EnvVar: "OS_USE_PRIVATE_IP",
			Name:   "openstack-use-private-ip",
			Usage:  "Connect over private (fixed) IP even if a Floating IP is attached",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_AVAILABILITY_ZONE",
			Name:   "openstack-availability-zone",
			Usage:  "OpenStack availability zone",
		},
		mcnflag.StringSliceFlag{
			EnvVar: "OS_SECURITY_GROUPS",
			Name:   "openstack-sec-groups",
			Usage:  "OpenStack security group names (repeatable)",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_KEYPAIR_NAME",
			Name:   "openstack-keypair-name",
			Usage:  "Existing Nova keypair name (requires --openstack-private-key-file)",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_PRIVATE_KEY_FILE",
			Name:   "openstack-private-key-file",
			Usage:  "Path to SSH private key file matching --openstack-keypair-name",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_USER_DATA_FILE",
			Name:   "openstack-user-data-file",
			Usage:  "Path to cloud-init user-data file",
		},
		mcnflag.BoolFlag{
			EnvVar: "OS_CONFIG_DRIVE",
			Name:   "openstack-config-drive",
			Usage:  "Enable Nova config drive",
		},
		mcnflag.StringSliceFlag{
			Name:  "openstack-tag",
			Usage: "Nova server tag (repeatable; e.g. --openstack-tag preemptible)",
		},
		mcnflag.StringSliceFlag{
			Name:  "openstack-metadata",
			Usage: "Nova server metadata in key=value format (repeatable)",
		},
		mcnflag.StringFlag{
			EnvVar: "OS_COMPUTE_API_VERSION",
			Name:   "openstack-compute-microversion",
			Usage:  "Nova Compute API microversion (e.g. 2.72)",
		},
		mcnflag.IntFlag{
			EnvVar: "OS_ACTIVE_TIMEOUT",
			Name:   "openstack-active-timeout",
			Usage:  "Timeout in seconds waiting for server to become ACTIVE",
			Value:  defaultActiveTimeout,
		},
		mcnflag.StringFlag{
			EnvVar: "OS_SSH_USER",
			Name:   "openstack-ssh-user",
			Usage:  "SSH username",
			Value:  drivers.DefaultSSHUser,
		},
		mcnflag.IntFlag{
			EnvVar: "OS_SSH_PORT",
			Name:   "openstack-ssh-port",
			Usage:  "SSH port",
			Value:  drivers.DefaultSSHPort,
		},
	}
}

func parseMetadata(entries []string) (map[string]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	res := make(map[string]string, len(entries))
	for _, entry := range entries {
		k, v, ok := strings.Cut(entry, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid --openstack-metadata entry %q: expected key=value", entry)
		}
		res[k] = v
	}
	return res, nil
}
