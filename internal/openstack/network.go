package openstack

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/gophercloud/gophercloud/v2/openstack/networking/v2/extensions/layer3/floatingips"
	"github.com/gophercloud/gophercloud/v2/openstack/networking/v2/networks"
	"github.com/gophercloud/gophercloud/v2/openstack/networking/v2/ports"
)

// ResolveNetworkID returns netID if set, or resolves a Neutron network by exact name.
func (c *GophercloudClient) ResolveNetworkID(ctx context.Context, netID, netName string) (string, error) {
	if netID != "" {
		return netID, nil
	}
	if netName == "" {
		return "", fmt.Errorf("network ID or name is required")
	}

	netClient, err := c.networkClient()
	if err != nil {
		return "", err
	}

	allPages, err := networks.List(netClient, networks.ListOpts{Name: netName}).AllPages(ctx)
	if err != nil {
		return "", fmt.Errorf("list networks named %q: %w", netName, err)
	}
	allNets, err := networks.ExtractNetworks(allPages)
	if err != nil {
		return "", fmt.Errorf("extract networks named %q: %w", netName, err)
	}

	var matched []networks.Network
	for _, n := range allNets {
		if n.Name == netName {
			matched = append(matched, n)
		}
	}

	switch len(matched) {
	case 0:
		return "", fmt.Errorf("network %q: %w", netName, ErrNotFound)
	case 1:
		return matched[0].ID, nil
	default:
		ids := make([]string, 0, len(matched))
		for _, n := range matched {
			ids = append(ids, n.ID)
		}
		return "", fmt.Errorf("network %q matched IDs [%s] (specify --openstack-net-id): %w",
			netName, strings.Join(ids, ", "), ErrMultipleFound)
	}
}

func (c *GophercloudClient) resolveNetworkByIDOrName(ctx context.Context, idOrName string) (string, error) {
	id, err := c.ResolveNetworkID(ctx, "", idOrName)
	if err == nil {
		return id, nil
	}
	if !IsNotFound(err) {
		return "", err
	}

	netClient, err := c.networkClient()
	if err != nil {
		return "", err
	}

	n, getErr := networks.Get(ctx, netClient, idOrName).Extract()
	if getErr != nil {
		if IsNotFound(getErr) {
			return "", fmt.Errorf("external network %q: %w", idOrName, ErrNotFound)
		}
		return "", fmt.Errorf("get network %q: %w", idOrName, getErr)
	}
	return n.ID, nil
}

// GetServerPort returns the Neutron port attached to serverID (optionally filtered by networkID).
func (c *GophercloudClient) GetServerPort(ctx context.Context, serverID, networkID string) (*PortInfo, error) {
	netClient, err := c.networkClient()
	if err != nil {
		return nil, err
	}
	allPages, err := ports.List(netClient, ports.ListOpts{
		DeviceID:  serverID,
		NetworkID: networkID,
	}).AllPages(ctx)
	if err != nil {
		return nil, fmt.Errorf("list ports for server %q: %w", serverID, err)
	}
	allPorts, err := ports.ExtractPorts(allPages)
	if err != nil {
		return nil, fmt.Errorf("extract ports for server %q: %w", serverID, err)
	}

	var matched []ports.Port
	for _, p := range allPorts {
		if p.DeviceID != serverID {
			continue
		}
		if networkID != "" && p.NetworkID != networkID {
			continue
		}
		matched = append(matched, p)
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("port for server %q (network=%q): %w", serverID, networkID, ErrNotFound)
	}
	p := matched[0]
	fixed := make([]string, 0, len(p.FixedIPs))
	for _, ip := range p.FixedIPs {
		if ip.IPAddress != "" {
			fixed = append(fixed, ip.IPAddress)
		}
	}
	return &PortInfo{ID: p.ID, FixedIPs: fixed}, nil
}

// AllocateFloatingIP creates a new Neutron floating IP in poolIDOrName and attaches it to portID.
func (c *GophercloudClient) AllocateFloatingIP(ctx context.Context, poolIDOrName, portID, description string) (*FloatingIPInfo, error) {
	netClient, err := c.networkClient()
	if err != nil {
		return nil, err
	}
	extNetID, err := c.resolveNetworkByIDOrName(ctx, poolIDOrName)
	if err != nil {
		return nil, fmt.Errorf("resolve floating IP pool %q: %w", poolIDOrName, err)
	}

	fip, err := floatingips.Create(ctx, netClient, floatingips.CreateOpts{
		FloatingNetworkID: extNetID,
		PortID:            portID,
		Description:       description,
	}).Extract()
	if err != nil {
		return nil, fmt.Errorf("allocate floating IP from %q: %w", poolIDOrName, err)
	}

	return &FloatingIPInfo{
		ID:     fip.ID,
		IP:     fip.FloatingIP,
		PortID: fip.PortID,
	}, nil
}

// FindFloatingIPByDescription locates a Neutron floating IP by exact description.
func (c *GophercloudClient) FindFloatingIPByDescription(ctx context.Context, description string) (*FloatingIPInfo, error) {
	if description == "" {
		return nil, fmt.Errorf("floating IP description is required")
	}
	netClient, err := c.networkClient()
	if err != nil {
		return nil, err
	}
	allPages, err := floatingips.List(netClient, floatingips.ListOpts{
		Description: description,
	}).AllPages(ctx)
	if err != nil {
		return nil, fmt.Errorf("list floating IPs by description %q: %w", description, err)
	}
	allFIPs, err := floatingips.ExtractFloatingIPs(allPages)
	if err != nil {
		return nil, fmt.Errorf("extract floating IPs by description %q: %w", description, err)
	}
	var matched []floatingips.FloatingIP
	for _, f := range allFIPs {
		if f.Description == description {
			matched = append(matched, f)
		}
	}
	switch len(matched) {
	case 0:
		return nil, fmt.Errorf("floating IP (%s): %w", description, ErrNotFound)
	case 1:
		return &FloatingIPInfo{
			ID:     matched[0].ID,
			IP:     matched[0].FloatingIP,
			PortID: matched[0].PortID,
		}, nil
	default:
		return nil, fmt.Errorf("floating IP (%s) matched %d records: %w", description, len(matched), ErrMultipleFound)
	}
}

// AssociateFloatingIP binds an existing unattached Neutron floating IP (by UUID or IP address) to portID.
func (c *GophercloudClient) AssociateFloatingIP(ctx context.Context, fipIDOrAddress, portID string) (*FloatingIPInfo, error) {
	netClient, err := c.networkClient()
	if err != nil {
		return nil, err
	}

	var current *floatingips.FloatingIP
	if net.ParseIP(fipIDOrAddress) != nil {
		allPages, err := floatingips.List(netClient, floatingips.ListOpts{
			FloatingIP: fipIDOrAddress,
		}).AllPages(ctx)
		if err != nil {
			return nil, fmt.Errorf("find floating IP %q: %w", fipIDOrAddress, err)
		}
		allFIPs, err := floatingips.ExtractFloatingIPs(allPages)
		if err != nil {
			return nil, fmt.Errorf("extract floating IP %q: %w", fipIDOrAddress, err)
		}
		var matched []floatingips.FloatingIP
		for _, f := range allFIPs {
			if f.FloatingIP == fipIDOrAddress {
				matched = append(matched, f)
			}
		}
		switch len(matched) {
		case 0:
			return nil, fmt.Errorf("floating IP %q: %w", fipIDOrAddress, ErrNotFound)
		case 1:
			current = &matched[0]
		default:
			return nil, fmt.Errorf("floating IP %q matched %d records (specify Floating IP UUID): %w",
				fipIDOrAddress, len(matched), ErrMultipleFound)
		}
	} else {
		fip, err := floatingips.Get(ctx, netClient, fipIDOrAddress).Extract()
		if err != nil {
			return nil, fmt.Errorf("get floating IP %q: %w", fipIDOrAddress, err)
		}
		current = fip
	}

	if current.PortID != "" && current.PortID != portID {
		return nil, fmt.Errorf("floating IP %q (%s) is already attached to port %q", fipIDOrAddress, current.ID, current.PortID)
	}

	updated, err := floatingips.Update(ctx, netClient, current.ID, floatingips.UpdateOpts{
		PortID: &portID,
	}).Extract()
	if err != nil {
		return nil, fmt.Errorf("associate floating IP %q with port %q: %w", fipIDOrAddress, portID, err)
	}

	return &FloatingIPInfo{
		ID:     updated.ID,
		IP:     updated.FloatingIP,
		PortID: updated.PortID,
	}, nil
}

// DisassociateFloatingIP detaches a floating IP only if it is still attached to expectedPortID
// (or unconditionally when expectedPortID is empty), ignoring HTTP 404.
func (c *GophercloudClient) DisassociateFloatingIP(ctx context.Context, fipID, expectedPortID string) error {
	netClient, err := c.networkClient()
	if err != nil {
		return err
	}
	if expectedPortID != "" {
		current, err := floatingips.Get(ctx, netClient, fipID).Extract()
		if err != nil {
			if IsNotFound(err) {
				return nil
			}
			return fmt.Errorf("check floating IP %q before disassociate: %w", fipID, err)
		}
		if current.PortID != expectedPortID {
			return nil
		}
	}

	empty := ""
	_, err = floatingips.Update(ctx, netClient, fipID, floatingips.UpdateOpts{
		PortID: &empty,
	}).Extract()
	if err != nil && !IsNotFound(err) {
		return fmt.Errorf("disassociate floating IP %q: %w", fipID, err)
	}
	return nil
}

// DeleteFloatingIP deletes a floating IP from Neutron, ignoring HTTP 404.
func (c *GophercloudClient) DeleteFloatingIP(ctx context.Context, fipID string) error {
	netClient, err := c.networkClient()
	if err != nil {
		return err
	}
	err = floatingips.Delete(ctx, netClient, fipID).ExtractErr()
	if err != nil && !IsNotFound(err) {
		return fmt.Errorf("delete floating IP %q: %w", fipID, err)
	}
	return nil
}

// ExtractServerIP selects a server IP address matching ipVersion (4 or 6).
// When preferPrivate is false, a floating IP is preferred over a fixed IP.
func ExtractServerIP(addresses map[string]any, netName string, ipVersion int, preferPrivate bool) (string, error) {
	if ipVersion != 4 && ipVersion != 6 {
		ipVersion = 4
	}

	keys := make([]string, 0, len(addresses))
	for k := range addresses {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if netName != "" {
		if _, ok := addresses[netName]; ok {
			ordered := []string{netName}
			for _, k := range keys {
				if k != netName {
					ordered = append(ordered, k)
				}
			}
			keys = ordered
		}
	}

	var fixedIP, floatingIP, fallbackIP string
	for _, k := range keys {
		rawList, ok := addresses[k].([]any)
		if !ok {
			continue
		}
		for _, item := range rawList {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			addr, _ := m["addr"].(string)
			if addr == "" || !matchesIPVersion(addr, m["version"], ipVersion) {
				continue
			}
			ipType, _ := m["OS-EXT-IPS:type"].(string)
			switch ipType {
			case "floating":
				if floatingIP == "" {
					floatingIP = addr
				}
			case "fixed":
				if fixedIP == "" {
					fixedIP = addr
				}
			default:
				if fallbackIP == "" {
					fallbackIP = addr
				}
			}
		}
	}

	if preferPrivate {
		if fixedIP != "" {
			return fixedIP, nil
		}
		if fallbackIP != "" {
			return fallbackIP, nil
		}
		if floatingIP != "" {
			return floatingIP, nil
		}
	} else {
		if floatingIP != "" {
			return floatingIP, nil
		}
		if fixedIP != "" {
			return fixedIP, nil
		}
		if fallbackIP != "" {
			return fallbackIP, nil
		}
	}

	return "", fmt.Errorf("no IPv%d address found in server addresses", ipVersion)
}

func matchesIPVersion(addr string, rawVersion any, expected int) bool {
	switch v := rawVersion.(type) {
	case float64:
		return int(v) == expected
	case int:
		return v == expected
	}
	parsed := net.ParseIP(addr)
	if parsed == nil {
		return false
	}
	if expected == 4 {
		return parsed.To4() != nil
	}
	return parsed.To4() == nil
}
