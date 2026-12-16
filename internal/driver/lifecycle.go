package driver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/docker/machine/libmachine/log"
	"github.com/docker/machine/libmachine/ssh"
	"github.com/docker/machine/libmachine/state"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/openstack"
)

// Create provisions an OpenStack instance and its supporting resources.
// If any step fails, resources created by this call are rolled back.
func (d *Driver) Create() error {
	if d.MachineUID == "" {
		uid, err := randomHex(8)
		if err != nil {
			return err
		}
		d.MachineUID = uid
	}

	ctx, cancel := d.activeContext()
	defer cancel()

	client, err := d.getClient(ctx)
	if err != nil {
		return err
	}
	d.recordResolvedContext(client.ResolvedContext())

	rollback := true
	defer func() {
		if !rollback {
			return
		}
		rbCtx, rbCancel := d.opContext()
		defer rbCancel()
		if cleanErr := d.cleanup(rbCtx, client, false); cleanErr != nil {
			log.Warnf("Rollback cleanup encountered errors: %v", cleanErr)
		}
	}()

	flavorID, err := client.ResolveFlavorID(ctx, d.FlavorID, d.FlavorName)
	if err != nil {
		return err
	}

	var imageID string
	if d.VolumeID == "" {
		imageID, err = client.ResolveImageID(ctx, d.ImageID, d.ImageName)
		if err != nil {
			return err
		}
	}

	netID, err := client.ResolveNetworkID(ctx, d.NetID, d.NetName)
	if err != nil {
		return err
	}

	var userData []byte
	if d.UserDataFile != "" {
		userData, err = os.ReadFile(d.UserDataFile)
		if err != nil {
			return fmt.Errorf("read user-data file %q: %w", d.UserDataFile, err)
		}
	}

	if err := d.prepareKeyPair(ctx, client); err != nil {
		return err
	}

	deleteOnTermination := false
	if d.BootFromVolume && d.VolumeID == "" {
		deleteOnTermination = !d.KeepVolumeOnTermination
	}

	log.Infof("Creating OpenStack instance %q...", d.MachineName)
	srv, err := client.CreateServer(ctx, openstack.CreateServerOptions{
		Name:                d.MachineName,
		FlavorID:            flavorID,
		ImageID:             imageID,
		VolumeID:            d.VolumeID,
		BootFromVolume:      d.BootFromVolume,
		VolumeSize:          d.VolumeSize,
		VolumeType:          d.VolumeType,
		DeleteOnTermination: deleteOnTermination,
		NetworkID:           netID,
		SecurityGroups:      d.SecurityGroups,
		KeyName:             d.KeyPairName,
		AvailabilityZone:    d.AvailabilityZone,
		UserData:            userData,
		ConfigDrive:         d.ConfigDrive,
		Tags:                d.Tags,
		Metadata:            buildServerMetadata(d.Metadata, d.MachineUID),
		Microversion:        d.ComputeMicroversion,
	})
	if err != nil {
		if openstack.IsTransient(err) || errors.Is(err, context.DeadlineExceeded) {
			probeCtx, probeCancel := d.opContext()
			if found, findErr := client.FindServerByMetadata(probeCtx, d.MachineName, metadataUIDKey, d.MachineUID); findErr == nil {
				d.InstanceID = found.ID
			}
			probeCancel()
		}
		return err
	}
	d.InstanceID = srv.ID

	log.Infof("Waiting for instance %q (%s) to become ACTIVE...", d.MachineName, d.InstanceID)
	activeSrv, err := client.WaitForServerStatus(ctx, d.InstanceID, "ACTIVE", d.pollInterval)
	if err != nil {
		return err
	}

	var attachedFIP string
	var port *openstack.PortInfo
	if d.FloatingIPPool != "" || d.FloatingIP != "" {
		port, err = waitForServerPort(ctx, client, d.InstanceID, netID, d.pollInterval)
		if err != nil {
			return err
		}
		d.ServerPortID = port.ID

		if d.FloatingIPPool != "" {
			fip, err := client.AllocateFloatingIP(ctx, d.FloatingIPPool, port.ID, fipDescription(d.MachineUID))
			if err != nil {
				if openstack.IsTransient(err) || errors.Is(err, context.DeadlineExceeded) {
					probeCtx, probeCancel := d.opContext()
					if found, findErr := client.FindFloatingIPByDescription(probeCtx, fipDescription(d.MachineUID)); findErr == nil {
						d.FloatingIPID = found.ID
						d.AllocatedFloatingIP = true
						d.AllocatedFloatingIPAddress = found.IP
					}
					probeCancel()
				}
				return err
			}
			d.FloatingIPID = fip.ID
			d.AllocatedFloatingIP = true
			d.AllocatedFloatingIPAddress = fip.IP
			attachedFIP = fip.IP
			log.Infof("Allocated Floating IP %s (%s)", fip.IP, fip.ID)
		} else {
			fip, err := client.AssociateFloatingIP(ctx, d.FloatingIP, port.ID)
			if err != nil {
				return err
			}
			d.FloatingIPID = fip.ID
			d.AllocatedFloatingIP = false
			attachedFIP = fip.IP
			log.Infof("Associated existing Floating IP %s (%s)", fip.IP, fip.ID)
		}
	}

	if !d.UsePrivateIP && attachedFIP != "" && d.IPVersion == 4 {
		d.IPAddress = attachedFIP
	} else {
		ip, err := resolveServerIP(ctx, client, activeSrv, d.InstanceID, netID, d.NetName, d.IPVersion, d.UsePrivateIP, port, d.pollInterval)
		if err != nil {
			return err
		}
		d.IPAddress = ip
	}

	rollback = false
	return nil
}

// Remove idempotently deletes driver-owned Floating IP, Nova server, and driver-created KeyPair.
func (d *Driver) Remove() error {
	if d.FloatingIPID == "" && d.InstanceID == "" && (!d.CreatedKeyPair || d.KeyPairName == "") && d.MachineUID == "" {
		return nil
	}

	ctx, cancel := d.opContext()
	defer cancel()

	client, err := d.getClient(ctx)
	if err != nil {
		return err
	}

	discoverErr := d.discoverOrphans(ctx, client)
	cleanupErr := d.cleanup(ctx, client, true)
	return errors.Join(discoverErr, cleanupErr)
}

func (d *Driver) discoverOrphans(ctx context.Context, client openstack.Client) error {
	if d.MachineUID == "" {
		return nil
	}
	var errs []error
	if d.InstanceID == "" && d.MachineName != "" {
		srv, err := client.FindServerByMetadata(ctx, d.MachineName, metadataUIDKey, d.MachineUID)
		if err == nil {
			log.Warnf("Recovered orphaned instance %s by %s=%s", srv.ID, metadataUIDKey, d.MachineUID)
			d.InstanceID = srv.ID
		} else if !openstack.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("discover orphaned instance: %w", err))
		}
	}
	if d.FloatingIPID == "" && d.FloatingIPPool != "" {
		fip, err := client.FindFloatingIPByDescription(ctx, fipDescription(d.MachineUID))
		if err == nil {
			log.Warnf("Recovered orphaned Floating IP %s (%s)", fip.IP, fip.ID)
			d.FloatingIPID = fip.ID
			d.AllocatedFloatingIP = true
		} else if !openstack.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("discover orphaned floating IP: %w", err))
		}
	}
	if !d.CreatedKeyPair && d.KeyPairName == "" && d.PrivateKeyFile == "" {
		d.KeyPairName = managedKeyPairName(d.MachineUID)
		d.CreatedKeyPair = true
	}
	return errors.Join(errs...)
}

func (d *Driver) cleanup(ctx context.Context, client openstack.Client, waitDelete bool) error {
	var errs []error

	if d.FloatingIPID != "" {
		if d.AllocatedFloatingIP {
			log.Debugf("Deleting driver-allocated Floating IP %s...", d.FloatingIPID)
			if err := client.DeleteFloatingIP(ctx, d.FloatingIPID); err != nil {
				errs = append(errs, err)
			} else {
				d.FloatingIPID = ""
				d.AllocatedFloatingIP = false
				d.AllocatedFloatingIPAddress = ""
			}
		} else {
			log.Debugf("Disassociating pre-existing Floating IP %s...", d.FloatingIPID)
			if err := client.DisassociateFloatingIP(ctx, d.FloatingIPID, d.ServerPortID); err != nil {
				errs = append(errs, err)
			} else {
				d.FloatingIPID = ""
			}
		}
	}

	if d.InstanceID != "" {
		serverID := d.InstanceID
		log.Debugf("Deleting server %s...", serverID)
		if err := client.DeleteServer(ctx, serverID); err != nil {
			errs = append(errs, err)
		} else {
			if waitDelete {
				waitCtx, cancel := context.WithTimeout(ctx, defaultDeleteWait)
				if waitErr := client.WaitForServerDeleted(waitCtx, serverID, d.pollInterval); waitErr != nil {
					log.Warnf("Waiting for server %s deletion did not finish cleanly: %v", serverID, waitErr)
				}
				cancel()
			}
			d.InstanceID = ""
			d.ServerPortID = ""
		}
	}

	if d.CreatedKeyPair && d.KeyPairName != "" {
		log.Debugf("Deleting driver-created keypair %s...", d.KeyPairName)
		if err := client.DeleteKeyPair(ctx, d.KeyPairName); err != nil {
			errs = append(errs, err)
		} else {
			d.CreatedKeyPair = false
			d.KeyPairName = ""
		}
	}

	return errors.Join(errs...)
}

// GetState returns the current docker-machine state corresponding to the Nova server status.
func (d *Driver) GetState() (state.State, error) {
	if d.InstanceID == "" {
		return state.None, nil
	}

	ctx, cancel := d.opContext()
	defer cancel()

	client, err := d.getClient(ctx)
	if err != nil {
		return state.None, err
	}

	srv, err := client.GetServer(ctx, d.InstanceID)
	if err != nil {
		if openstack.IsNotFound(err) {
			return state.None, nil
		}
		return state.None, err
	}
	return mapServerStatus(strings.ToUpper(srv.Status)), nil
}

// Start brings a stopped, paused, suspended, or shelved Nova server back to ACTIVE.
func (d *Driver) Start() error {
	if d.InstanceID == "" {
		return fmt.Errorf("instance ID is not set")
	}
	ctx, cancel := d.activeContext()
	defer cancel()

	client, err := d.getClient(ctx)
	if err != nil {
		return err
	}

	srv, err := client.GetServer(ctx, d.InstanceID)
	if err != nil {
		return err
	}

	switch strings.ToUpper(srv.Status) {
	case "ACTIVE":
		return nil
	case "PAUSED":
		if err := client.UnpauseServer(ctx, d.InstanceID); err != nil {
			return err
		}
	case "SUSPENDED":
		if err := client.ResumeServer(ctx, d.InstanceID); err != nil {
			return err
		}
	case "SHELVED", "SHELVED_OFFLOADED":
		if err := client.UnshelveServer(ctx, d.InstanceID); err != nil {
			return err
		}
	case "EXPIRED":
		return fmt.Errorf("instance %q is EXPIRED (preempted) and cannot be started; remove and recreate it", d.InstanceID)
	default:
		if err := client.StartServer(ctx, d.InstanceID); err != nil {
			return err
		}
	}

	_, err = client.WaitForServerStatus(ctx, d.InstanceID, "ACTIVE", d.pollInterval)
	return err
}

// Stop gracefully shuts down the Nova server and waits until it reaches SHUTOFF.
func (d *Driver) Stop() error {
	if d.InstanceID == "" {
		return fmt.Errorf("instance ID is not set")
	}
	ctx, cancel := d.activeContext()
	defer cancel()

	client, err := d.getClient(ctx)
	if err != nil {
		return err
	}
	srv, err := client.GetServer(ctx, d.InstanceID)
	if err != nil {
		return err
	}
	switch strings.ToUpper(srv.Status) {
	case "SHUTOFF", "STOPPED", "EXPIRED":
		return nil
	}
	if err := client.StopServer(ctx, d.InstanceID); err != nil {
		return err
	}
	_, err = client.WaitForServerStatus(ctx, d.InstanceID, "SHUTOFF", d.pollInterval)
	return err
}

// Restart performs a soft reboot of the Nova server.
func (d *Driver) Restart() error {
	if d.InstanceID == "" {
		return fmt.Errorf("instance ID is not set")
	}
	ctx, cancel := d.opContext()
	defer cancel()

	client, err := d.getClient(ctx)
	if err != nil {
		return err
	}
	return client.RebootServer(ctx, d.InstanceID, false)
}

// Kill stops the Nova server via Stop.
func (d *Driver) Kill() error {
	return d.Stop()
}

func (d *Driver) recordResolvedContext(rc openstack.ResolvedContext) {
	if d.Region == "" && rc.Region != "" {
		d.Region = rc.Region
	}
	if d.EndpointType == "" && rc.EndpointType != "" {
		d.EndpointType = rc.EndpointType
	}
	if d.ResolvedProjectID == "" && rc.ProjectID != "" {
		d.ResolvedProjectID = rc.ProjectID
	}
}

func (d *Driver) prepareKeyPair(ctx context.Context, client openstack.Client) error {
	keyPath := d.GetSSHKeyPath()
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return fmt.Errorf("create SSH key directory: %w", err)
	}

	if d.KeyPairName != "" {
		raw, err := os.ReadFile(d.PrivateKeyFile)
		if err != nil {
			return fmt.Errorf("read private key file %q: %w", d.PrivateKeyFile, err)
		}
		if err := os.WriteFile(keyPath, raw, 0o600); err != nil {
			return fmt.Errorf("write machine SSH private key: %w", err)
		}
		d.CreatedKeyPair = false
		return nil
	}

	if err := ssh.GenerateSSHKey(keyPath); err != nil {
		return fmt.Errorf("generate SSH key: %w", err)
	}
	pubKey, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		return fmt.Errorf("read generated SSH public key: %w", err)
	}

	kpName := managedKeyPairName(d.MachineUID)
	if err := client.CreateKeyPair(ctx, kpName, strings.TrimSpace(string(pubKey))); err != nil {
		if openstack.IsTransient(err) || errors.Is(err, context.DeadlineExceeded) {
			d.KeyPairName = kpName
			d.CreatedKeyPair = true
		}
		return err
	}

	d.KeyPairName = kpName
	d.CreatedKeyPair = true
	return nil
}
