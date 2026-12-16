# docker-machine-driver-openstack-v2

[![CI](https://github.com/Wolfeg/docker-machine-driver-openstack-v2/actions/workflows/ci.yml/badge.svg)](https://github.com/Wolfeg/docker-machine-driver-openstack-v2/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Wolfeg/docker-machine-driver-openstack-v2)](https://github.com/Wolfeg/docker-machine-driver-openstack-v2/releases)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)

Standalone external `docker-machine` / GitLab Runner (`docker+machine`) driver for modern OpenStack clouds, built on `github.com/gophercloud/gophercloud/v2`.

Because the legacy built-in `openstack` driver is hardcoded in `docker-machine`'s `CoreDrivers`, this external plugin registers under the driver name `openstack-v2` (`--driver openstack-v2`).

## Key Features

- **Keystone v3 & `clouds.yaml`:** supports Application Credentials (`v3applicationcredential`), username/password, `clouds.yaml` (`--openstack-cloud` / `OS_CLOUD`), and common `OS_*` environment variables with CLI overrides.
- **Modern OpenStack APIs:** Glance v2 image lookup, Neutron v2 networking, Nova v2 microversions (`--openstack-compute-microversion`), server tags (`>= 2.52` via `--openstack-tag`), and metadata (`--openstack-metadata`).
- **Cinder Boot-from-Volume:** launch instances on flavors without local disks (`--openstack-boot-from-volume`, `--openstack-volume-size`, `--openstack-volume-type`, auto-deleting boot volumes on `rm` by default) or boot from an existing `--openstack-volume-id`.
- **Flexible Networking:** supports private-network-only VMs (no Floating IP required), auto-allocated Floating IPs from a pool, or pre-existing Floating IPs (guarded against stealing/detaching in-use IPs), plus `--openstack-use-private-ip`.
- **Resilient & Idempotent Cleanup:** tracks driver-owned resources (server metadata `docker-machine-uid`, Floating IP description `docker-machine-uid:<uid>`, and deterministic `dm-<uid>` KeyPair names) for orphan recovery on interrupted `create`, retries rate limits (`429`) and transient polling errors, verifies project/region context, deletes only driver-owned resources on `rm`, and tolerates HTTP `404`.
- **Preemptible VM Friendly:** supports Nova tags (e.g. `2.72` + `preemptible` in Selectel) and maps non-standard `EXPIRED` status to `Stopped`.

## Requirements

- `docker-machine` (recommended: [GitLab fork](https://gitlab.com/gitlab-org/ci-cd/docker-machine)).
- OpenStack cloud with **Keystone v3**, **Glance v2**, **Neutron v2**, and **Nova v2.1+** (`>= 2.52` for `--openstack-tag`, `>= 2.67` for `--openstack-volume-type`).
- Go `1.26.5+` (only when building from source).

## Installation

### From GitHub Releases

Download the prebuilt binary for your platform (`linux-amd64`, `linux-arm64`, `darwin-amd64`, or `darwin-arm64`), save it as `docker-machine-driver-openstack-v2` in `$PATH`, and make it executable:

```bash
curl -fsSL https://github.com/Wolfeg/docker-machine-driver-openstack-v2/releases/latest/download/docker-machine-driver-openstack-v2-linux-amd64 \
  -o /usr/local/bin/docker-machine-driver-openstack-v2
chmod +x /usr/local/bin/docker-machine-driver-openstack-v2
```

Verify installation:

```bash
docker-machine create --driver openstack-v2 --help
```

SHA-256 checksums (`checksums.txt`) are published alongside each release.

### From Source

```bash
git clone https://github.com/Wolfeg/docker-machine-driver-openstack-v2.git
cd docker-machine-driver-openstack-v2
go build -o /usr/local/bin/docker-machine-driver-openstack-v2 .
```

## Quick Examples

### 1. Using `clouds.yaml` (Recommended)

`~/.config/openstack/clouds.yaml`:

```yaml
clouds:
  my-cloud:
    auth_type: v3applicationcredential
    auth:
      auth_url: https://cloud.api.example.com/identity/v3
      application_credential_id: "<app-cred-id>"
      application_credential_secret: "<app-cred-secret>"
    region_name: ru-9
    interface: public
```

### 2. Selectel Preemptible VM + Boot-from-Volume + Auto Floating IP

```bash
docker-machine create --driver openstack-v2 \
  --openstack-cloud my-cloud \
  --openstack-availability-zone ru-9a \
  --openstack-flavor-name SL1.2-4096 \
  --openstack-image-name "Ubuntu 24.04 LTS 64-bit" \
  --openstack-boot-from-volume \
  --openstack-volume-size 20 \
  --openstack-volume-type fast.ru-9a \
  --openstack-net-name private-net \
  --openstack-floatingip-pool external-network \
  --openstack-sec-groups default \
  --openstack-compute-microversion 2.72 \
  --openstack-tag preemptible \
  --openstack-ssh-user root \
  ci-worker-1
```

On `docker-machine rm ci-worker-1`, the driver automatically deletes the allocated Floating IP, the Nova server (and its boot volume), and the generated SSH KeyPair.

### 3. Private-Network-Only VM (e.g. VK Cloud / Internal GitLab Runner)

Omit `--openstack-floatingip-pool` and `--openstack-floatingip`:

```bash
docker-machine create --driver openstack-v2 \
  --openstack-cloud my-cloud \
  --openstack-flavor-name Basic-2-4-20 \
  --openstack-image-name "Ubuntu-24.04-202408" \
  --openstack-boot-from-volume \
  --openstack-volume-size 20 \
  --openstack-volume-type ceph-ssd \
  --openstack-net-name ci-private-net \
  --openstack-metadata env=ci \
  --openstack-ssh-user ubuntu \
  ci-private-1
```

### 4. GitLab Runner (`config.toml`)

```toml
[[runners]]
  name = "openstack-autoscale"
  executor = "docker+machine"
  [runners.machine]
    MachineDriver = "openstack-v2"
    MachineName = "gitlab-runner-%s"
    MachineOptions = [
      "openstack-cloud=my-cloud",
      "openstack-availability-zone=ru-9a",
      "openstack-flavor-name=SL1.2-4096",
      "openstack-image-name=Ubuntu 24.04 LTS 64-bit",
      "openstack-boot-from-volume",
      "openstack-volume-size=20",
      "openstack-volume-type=fast.ru-9a",
      "openstack-net-name=private-net",
      "openstack-compute-microversion=2.72",
      "openstack-tag=preemptible",
      "openstack-ssh-user=root",
    ]
```

## Options

Run `docker-machine create --driver openstack-v2 --help` to see all available flags. Configuration precedence is `CLI flags > OS_* environment variables > clouds.yaml`.

### Authentication, `clouds.yaml` & Service Catalog

| Flag | Type | Default | Env Var | Description |
| --- | --- | --- | --- | --- |
| `--openstack-cloud` | `string` | — | `OS_CLOUD` | Cloud profile name from `clouds.yaml` (supports `OS_CLIENT_CONFIG_FILE`) |
| `--openstack-auth-url` | `string` | — | `OS_AUTH_URL` | Keystone v3 authentication URL (required if `--openstack-cloud` is unset) |
| `--openstack-username` | `string` | — | `OS_USERNAME` | OpenStack username |
| `--openstack-user-id` | `string` | — | `OS_USER_ID` | OpenStack user ID |
| `--openstack-password` | `string` | — | `OS_PASSWORD` | OpenStack password |
| `--openstack-application-credential-id` | `string` | — | `OS_APPLICATION_CREDENTIAL_ID` | Keystone v3 Application Credential ID |
| `--openstack-application-credential-name` | `string` | — | `OS_APPLICATION_CREDENTIAL_NAME` | Keystone v3 Application Credential name (used with username or user ID) |
| `--openstack-application-credential-secret` | `string` | — | `OS_APPLICATION_CREDENTIAL_SECRET` | Keystone v3 Application Credential secret |
| `--openstack-project-id` | `string` | — | `OS_PROJECT_ID` | OpenStack project (tenant) ID |
| `--openstack-project-name` | `string` | — | `OS_PROJECT_NAME` | OpenStack project (tenant) name |
| `--openstack-domain-id` | `string` | — | `OS_DOMAIN_ID` | OpenStack domain ID (fallback for user/project domain) |
| `--openstack-domain-name` | `string` | — | `OS_DOMAIN_NAME` | OpenStack domain name (fallback for user/project domain) |
| `--openstack-user-domain-id` | `string` | — | `OS_USER_DOMAIN_ID` | OpenStack user domain ID |
| `--openstack-user-domain-name` | `string` | — | `OS_USER_DOMAIN_NAME` | OpenStack user domain name |
| `--openstack-project-domain-id` | `string` | — | `OS_PROJECT_DOMAIN_ID` | OpenStack project domain ID |
| `--openstack-project-domain-name` | `string` | — | `OS_PROJECT_DOMAIN_NAME` | OpenStack project domain name |
| `--openstack-region` | `string` | — | `OS_REGION_NAME` | OpenStack region name or `region_id` |
| `--openstack-endpoint-type` | `string` | `public` | `OS_INTERFACE` | Service catalog interface: `public`, `internal`, or `admin` |
| `--openstack-cacert` | `string` | — | `OS_CACERT` | Path to custom CA certificate bundle for OpenStack API |
| `--openstack-insecure` | `bool` | `false` | `OS_INSECURE` | Disable TLS certificate verification for OpenStack API |

### Compute, Images & Cinder Boot-from-Volume

| Flag | Type | Default | Env Var | Description |
| --- | --- | --- | --- | --- |
| `--openstack-flavor-id` | `string` | — | `OS_FLAVOR_ID` | Nova flavor ID (either ID or name is required) |
| `--openstack-flavor-name` | `string` | — | `OS_FLAVOR_NAME` | Nova flavor name (exact match) |
| `--openstack-image-id` | `string` | — | `OS_IMAGE_ID` | Glance v2 image ID |
| `--openstack-image-name` | `string` | — | `OS_IMAGE_NAME` | Glance v2 active image name (exact match) |
| `--openstack-volume-id` | `string` | — | `OS_VOLUME_ID` | Existing Cinder volume ID to boot from (preserved on `rm`) |
| `--openstack-boot-from-volume` | `bool` | `false` | `OS_BOOT_FROM_VOLUME` | Create a Cinder boot volume from image instead of using local flavor disk |
| `--openstack-volume-size` | `int` | `0` | `OS_VOLUME_SIZE` | Boot volume size in GiB (required `> 0` with `--openstack-boot-from-volume`) |
| `--openstack-volume-type` | `string` | — | `OS_VOLUME_TYPE` | Boot volume type (requires `--openstack-boot-from-volume`; auto-raises Nova microversion to `>= 2.67`) |
| `--openstack-keep-volume-on-termination` | `bool` | `false` | `OS_KEEP_VOLUME_ON_TERMINATION` | Keep driver-created boot volume when the server is deleted (deleted by default) |
| `--openstack-availability-zone` | `string` | — | `OS_AVAILABILITY_ZONE` | Nova availability zone |
| `--openstack-sec-groups` | `[]string` | — | `OS_SECURITY_GROUPS` | Security group names (repeatable or comma-separated) |
| `--openstack-keypair-name` | `string` | — | `OS_KEYPAIR_NAME` | Existing Nova keypair name (requires `--openstack-private-key-file`; not deleted on `rm`) |
| `--openstack-private-key-file` | `string` | — | `OS_PRIVATE_KEY_FILE` | Path to SSH private key file matching `--openstack-keypair-name` |
| `--openstack-user-data-file` | `string` | — | `OS_USER_DATA_FILE` | Path to cloud-init user-data file |
| `--openstack-config-drive` | `bool` | `false` | `OS_CONFIG_DRIVE` | Enable Nova config drive |
| `--openstack-tag` | `[]string` | — | — | Nova server tag (repeatable or comma-separated; auto-raises microversion to `>= 2.52`) |
| `--openstack-metadata` | `[]string` | — | — | Nova server metadata in `key=value` format (repeatable) |
| `--openstack-compute-microversion` | `string` | — | `OS_COMPUTE_API_VERSION` | Nova Compute API microversion (`major.minor`, `2`, `2.0`, or `latest`/`2.latest`; auto-raised if below feature minimum) |
| `--openstack-active-timeout` | `int` | `300` | `OS_ACTIVE_TIMEOUT` | Overall timeout in seconds for `create`, `start`, and `stop` state waits |

### Networking & SSH

| Flag | Type | Default | Env Var | Description |
| --- | --- | --- | --- | --- |
| `--openstack-net-id` | `string` | — | `OS_NETWORK_ID` | Neutron network ID (either ID or name is required) |
| `--openstack-net-name` | `string` | — | `OS_NETWORK_NAME` | Neutron network name (exact match) |
| `--openstack-floatingip-pool` | `string` | — | `OS_FLOATINGIP_POOL` | External network name or ID to allocate a Floating IP from (auto-deleted on `rm`) |
| `--openstack-floatingip` | `string` | — | `OS_FLOATINGIP` | Pre-existing Floating IP address or UUID to attach (disassociated, not deleted on `rm`) |
| `--openstack-ip-version` | `int` | `4` | `OS_IP_VERSION` | IP version used for machine access (`4` or `6`) |
| `--openstack-use-private-ip` | `bool` | `false` | `OS_USE_PRIVATE_IP` | Connect over private (fixed) IP even if a Floating IP is attached |
| `--openstack-ssh-user` | `string` | `root` | `OS_SSH_USER` | SSH username |
| `--openstack-ssh-port` | `int` | `22` | `OS_SSH_PORT` | SSH port (`1..65535`) |

## Operational Notes

- **Security Groups:** ensure the selected security group allows inbound TCP `22` (SSH) and TCP `2376` (Docker daemon TLS) from the machine running `docker-machine` / GitLab Runner.
- **Secrets Hygiene:** `docker-machine` stores driver fields in `config.json` (and prints them via `docker-machine inspect`). Prefer `--openstack-cloud` (`clouds.yaml` with `0600` permissions) so passwords and Application Credential secrets are not persisted in machine configs.
- **High-Scale Autoscaling & KeyPair Quota:** by default, the driver creates one ephemeral Nova keypair (`dm-<uid>`) per VM and deletes it on `rm`. For large GitLab Runner fleets (Nova's default `key_pairs` quota is 100), pass a shared pre-created keypair via `--openstack-keypair-name` + `--openstack-private-key-file`.
- **Keep Boot Volume on Rollback:** if `--openstack-keep-volume-on-termination` is enabled and `create` fails after Nova has already created the boot volume, deleting the server during rollback preserves that Cinder volume by design.

## Development

```bash
go vet ./...
go test -race -v ./...
go build -o docker-machine-driver-openstack-v2 .
```

## License

Licensed under the [Apache License 2.0](LICENSE).
