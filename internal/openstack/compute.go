package openstack

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/compute/v2/flavors"
	"github.com/gophercloud/gophercloud/v2/openstack/compute/v2/keypairs"
	"github.com/gophercloud/gophercloud/v2/openstack/compute/v2/servers"
)

// ResolveFlavorID returns flavorID if set, or resolves a Nova flavor by exact name.
func (c *GophercloudClient) ResolveFlavorID(ctx context.Context, flavorID, flavorName string) (string, error) {
	if flavorID != "" {
		return flavorID, nil
	}
	if flavorName == "" {
		return "", fmt.Errorf("flavor ID or name is required")
	}

	compute, err := c.computeClient()
	if err != nil {
		return "", err
	}

	allPages, err := flavors.ListDetail(compute, flavors.ListOpts{}).AllPages(ctx)
	if err != nil {
		return "", fmt.Errorf("list flavors: %w", err)
	}

	allFlavors, err := flavors.ExtractFlavors(allPages)
	if err != nil {
		return "", fmt.Errorf("extract flavors: %w", err)
	}

	var matched []string
	for _, f := range allFlavors {
		if f.Name == flavorName {
			matched = append(matched, f.ID)
		}
	}

	switch len(matched) {
	case 0:
		return "", fmt.Errorf("flavor %q: %w", flavorName, ErrNotFound)
	case 1:
		return matched[0], nil
	default:
		return "", fmt.Errorf("flavor %q matched IDs [%s] (specify --openstack-flavor-id): %w",
			flavorName, strings.Join(matched, ", "), ErrMultipleFound)
	}
}

// CreateKeyPair imports an SSH public key into Nova under the given name.
func (c *GophercloudClient) CreateKeyPair(ctx context.Context, name, publicKey string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	_, err = keypairs.Create(ctx, compute, keypairs.CreateOpts{
		Name:      name,
		PublicKey: publicKey,
	}).Extract()
	if err != nil {
		return fmt.Errorf("create keypair %q: %w", name, err)
	}
	return nil
}

// DeleteKeyPair deletes a Nova keypair, ignoring HTTP 404.
func (c *GophercloudClient) DeleteKeyPair(ctx context.Context, name string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	err = keypairs.Delete(ctx, compute, name, keypairs.DeleteOpts{}).ExtractErr()
	if err != nil && !IsNotFound(err) {
		return fmt.Errorf("delete keypair %q: %w", name, err)
	}
	return nil
}

// CreateServer provisions a Nova server, automatically selecting the required API microversion.
func (c *GophercloudClient) CreateServer(ctx context.Context, opts CreateServerOptions) (*ServerInfo, error) {
	requiredMV := []string{opts.Microversion}
	if len(opts.Tags) > 0 {
		requiredMV = append(requiredMV, MicroversionTags)
	}
	if opts.BootFromVolume && opts.VolumeID == "" && opts.VolumeType != "" {
		requiredMV = append(requiredMV, MicroversionVolumeType)
	}

	mv, err := MaxMicroversion(requiredMV...)
	if err != nil {
		return nil, err
	}

	createOpts := servers.CreateOpts{
		Name:             opts.Name,
		FlavorRef:        opts.FlavorID,
		SecurityGroups:   opts.SecurityGroups,
		AvailabilityZone: opts.AvailabilityZone,
		UserData:         opts.UserData,
		Metadata:         opts.Metadata,
		Tags:             opts.Tags,
	}
	if opts.ConfigDrive {
		cd := true
		createOpts.ConfigDrive = &cd
	}
	if opts.NetworkID != "" {
		createOpts.Networks = []servers.Network{{UUID: opts.NetworkID}}
	}

	switch {
	case opts.VolumeID != "":
		createOpts.BlockDevice = []servers.BlockDevice{{
			SourceType:          servers.SourceVolume,
			DestinationType:     servers.DestinationVolume,
			UUID:                opts.VolumeID,
			BootIndex:           0,
			DeleteOnTermination: opts.DeleteOnTermination,
		}}
	case opts.BootFromVolume:
		createOpts.BlockDevice = []servers.BlockDevice{{
			SourceType:          servers.SourceImage,
			DestinationType:     servers.DestinationVolume,
			UUID:                opts.ImageID,
			VolumeSize:          opts.VolumeSize,
			VolumeType:          opts.VolumeType,
			BootIndex:           0,
			DeleteOnTermination: opts.DeleteOnTermination,
		}}
	default:
		createOpts.ImageRef = opts.ImageID
	}

	var builder servers.CreateOptsBuilder = createOpts
	if opts.KeyName != "" {
		builder = keypairs.CreateOptsExt{
			CreateOptsBuilder: createOpts,
			KeyName:           opts.KeyName,
		}
	}

	baseCompute, err := c.computeClient()
	if err != nil {
		return nil, err
	}
	computeClient := *baseCompute
	if mv != "" {
		computeClient.Microversion = mv
	}

	srv, err := servers.Create(ctx, &computeClient, builder, nil).Extract()
	if err != nil {
		if mv != "" && gophercloud.ResponseCodeIs(err, http.StatusNotAcceptable) {
			return nil, fmt.Errorf("create server %q (Nova microversion %q is not supported by this cloud; check max compute API version): %w", opts.Name, mv, err)
		}
		return nil, fmt.Errorf("create server %q: %w", opts.Name, err)
	}

	return toServerInfo(srv), nil
}

const maxTransientPollErrors = 5

// GetServer retrieves current server metadata and status.
func (c *GophercloudClient) GetServer(ctx context.Context, serverID string) (*ServerInfo, error) {
	compute, err := c.computeClient()
	if err != nil {
		return nil, err
	}
	srv, err := servers.Get(ctx, compute, serverID).Extract()
	if err != nil {
		return nil, fmt.Errorf("get server %q: %w", serverID, err)
	}
	return toServerInfo(srv), nil
}

// FindServerByMetadata locates a server by exact name and matching metadata key/value.
func (c *GophercloudClient) FindServerByMetadata(ctx context.Context, name, key, value string) (*ServerInfo, error) {
	compute, err := c.computeClient()
	if err != nil {
		return nil, err
	}
	nameFilter := "^" + regexp.QuoteMeta(name) + "$"
	allPages, err := servers.List(compute, servers.ListOpts{Name: nameFilter}).AllPages(ctx)
	if err != nil {
		return nil, fmt.Errorf("list servers named %q: %w", name, err)
	}
	allServers, err := servers.ExtractServers(allPages)
	if err != nil {
		return nil, fmt.Errorf("extract servers named %q: %w", name, err)
	}

	var matched []*servers.Server
	for i := range allServers {
		s := &allServers[i]
		if s.Name == name && s.Metadata[key] == value {
			matched = append(matched, s)
		}
	}
	switch len(matched) {
	case 0:
		return nil, fmt.Errorf("server %q (%s=%s): %w", name, key, value, ErrNotFound)
	case 1:
		return toServerInfo(matched[0]), nil
	default:
		return nil, fmt.Errorf("server %q (%s=%s) matched %d records: %w", name, key, value, len(matched), ErrMultipleFound)
	}
}

// WaitForServerStatus polls until the server reaches targetStatus or enters ERROR/context cancellation.
// Transient HTTP (429/5xx) and network errors are retried up to maxTransientPollErrors consecutive times.
func (c *GophercloudClient) WaitForServerStatus(ctx context.Context, serverID, targetStatus string, pollInterval time.Duration) (*ServerInfo, error) {
	compute, err := c.computeClient()
	if err != nil {
		return nil, err
	}
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	target := strings.ToUpper(targetStatus)

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	var transientCount int
	var lastStatus string
	for {
		srv, err := servers.Get(ctx, compute, serverID).Extract()
		if err != nil {
			if IsTransient(err) && transientCount < maxTransientPollErrors {
				transientCount++
			} else {
				return nil, fmt.Errorf("poll server %q: %w", serverID, err)
			}
		} else {
			transientCount = 0
			lastStatus = strings.ToUpper(srv.Status)
			if lastStatus == target {
				return toServerInfo(srv), nil
			}
			if lastStatus == "ERROR" {
				if srv.Fault.Message != "" {
					return nil, fmt.Errorf("server %q entered ERROR state: %s", serverID, srv.Fault.Message)
				}
				return nil, fmt.Errorf("server %q entered ERROR state", serverID)
			}
			if lastStatus == "DELETED" || lastStatus == "SOFT_DELETED" || lastStatus == "EXPIRED" {
				return nil, fmt.Errorf("server %q entered terminal state %s while waiting for %s", serverID, lastStatus, target)
			}
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for server %q status %s (last status %s): %w", serverID, target, lastStatus, ctx.Err())
		case <-ticker.C:
		}
	}
}

// WaitForServerDeleted polls until the server returns 404 or DELETED, or until ctx expires.
func (c *GophercloudClient) WaitForServerDeleted(ctx context.Context, serverID string, pollInterval time.Duration) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	var transientCount int
	for {
		srv, err := servers.Get(ctx, compute, serverID).Extract()
		if err != nil {
			if IsNotFound(err) {
				return nil
			}
			if IsTransient(err) && transientCount < maxTransientPollErrors {
				transientCount++
			} else {
				return fmt.Errorf("poll server %q deletion: %w", serverID, err)
			}
		} else {
			transientCount = 0
			status := strings.ToUpper(srv.Status)
			if status == "DELETED" || status == "SOFT_DELETED" {
				return nil
			}
			if status == "ERROR" {
				return fmt.Errorf("server %q entered ERROR state during deletion", serverID)
			}
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for server %q deletion: %w", serverID, ctx.Err())
		case <-ticker.C:
		}
	}
}

// DeleteServer removes a Nova server, ignoring HTTP 404.
func (c *GophercloudClient) DeleteServer(ctx context.Context, serverID string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	err = servers.Delete(ctx, compute, serverID).ExtractErr()
	if err != nil && !IsNotFound(err) {
		return fmt.Errorf("delete server %q: %w", serverID, err)
	}
	return nil
}

// StartServer starts a stopped Nova server.
func (c *GophercloudClient) StartServer(ctx context.Context, serverID string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	if err := servers.Start(ctx, compute, serverID).ExtractErr(); err != nil {
		return fmt.Errorf("start server %q: %w", serverID, err)
	}
	return nil
}

// StopServer gracefully stops a Nova server.
func (c *GophercloudClient) StopServer(ctx context.Context, serverID string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	if err := servers.Stop(ctx, compute, serverID).ExtractErr(); err != nil {
		return fmt.Errorf("stop server %q: %w", serverID, err)
	}
	return nil
}

// UnpauseServer unpauses a paused Nova server.
func (c *GophercloudClient) UnpauseServer(ctx context.Context, serverID string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	if err := servers.Unpause(ctx, compute, serverID).ExtractErr(); err != nil {
		return fmt.Errorf("unpause server %q: %w", serverID, err)
	}
	return nil
}

// ResumeServer resumes a suspended Nova server.
func (c *GophercloudClient) ResumeServer(ctx context.Context, serverID string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	if err := servers.Resume(ctx, compute, serverID).ExtractErr(); err != nil {
		return fmt.Errorf("resume server %q: %w", serverID, err)
	}
	return nil
}

// UnshelveServer unshelves a shelved Nova server.
func (c *GophercloudClient) UnshelveServer(ctx context.Context, serverID string) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	if err := servers.Unshelve(ctx, compute, serverID, nil).ExtractErr(); err != nil {
		return fmt.Errorf("unshelve server %q: %w", serverID, err)
	}
	return nil
}

// RebootServer performs a soft or hard reboot of a Nova server.
func (c *GophercloudClient) RebootServer(ctx context.Context, serverID string, hard bool) error {
	compute, err := c.computeClient()
	if err != nil {
		return err
	}
	method := servers.SoftReboot
	if hard {
		method = servers.HardReboot
	}
	if err := servers.Reboot(ctx, compute, serverID, servers.RebootOpts{Type: method}).ExtractErr(); err != nil {
		return fmt.Errorf("reboot server %q: %w", serverID, err)
	}
	return nil
}

func toServerInfo(srv *servers.Server) *ServerInfo {
	return &ServerInfo{
		ID:        srv.ID,
		Status:    srv.Status,
		Addresses: srv.Addresses,
		Metadata:  srv.Metadata,
	}
}
