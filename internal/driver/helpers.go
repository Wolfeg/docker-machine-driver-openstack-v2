package driver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"time"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/openstack"
)

func buildServerMetadata(userMeta map[string]string, uid string) map[string]string {
	out := make(map[string]string, len(userMeta)+1)
	for k, v := range userMeta {
		out[k] = v
	}
	if uid != "" {
		out[metadataUIDKey] = uid
	}
	return out
}

func waitForServerPort(ctx context.Context, client openstack.Client, serverID, netID string, pollInterval time.Duration) (*openstack.PortInfo, error) {
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	waitCtx, cancel := context.WithTimeout(ctx, defaultIPResolveWait)
	defer cancel()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		port, err := client.GetServerPort(waitCtx, serverID, netID)
		if err == nil {
			return port, nil
		}
		if !openstack.IsNotFound(err) && !openstack.IsTransient(err) {
			return nil, err
		}
		select {
		case <-waitCtx.Done():
			return nil, fmt.Errorf("wait for server %q port: %w (last error: %v)", serverID, waitCtx.Err(), err)
		case <-ticker.C:
		}
	}
}

func resolveServerIP(
	ctx context.Context,
	client openstack.Client,
	activeSrv *openstack.ServerInfo,
	serverID, netID, netName string,
	ipVersion int,
	preferPrivate bool,
	knownPort *openstack.PortInfo,
	pollInterval time.Duration,
) (string, error) {
	if activeSrv != nil {
		if ip, err := openstack.ExtractServerIP(activeSrv.Addresses, netName, ipVersion, preferPrivate); err == nil {
			return ip, nil
		}
	}
	if knownPort != nil {
		if ip := pickIPByVersion(knownPort.FixedIPs, ipVersion); ip != "" {
			return ip, nil
		}
	}

	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	waitCtx, cancel := context.WithTimeout(ctx, defaultIPResolveWait)
	defer cancel()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	var lastErr error
	for {
		srv, err := client.GetServer(waitCtx, serverID)
		if err == nil {
			if ip, ipErr := openstack.ExtractServerIP(srv.Addresses, netName, ipVersion, preferPrivate); ipErr == nil {
				return ip, nil
			} else {
				lastErr = ipErr
			}
		} else {
			lastErr = err
		}

		if port, portErr := client.GetServerPort(waitCtx, serverID, netID); portErr == nil {
			if ip := pickIPByVersion(port.FixedIPs, ipVersion); ip != "" {
				return ip, nil
			}
		}

		select {
		case <-waitCtx.Done():
			return "", fmt.Errorf("resolve server %q IPv%d address: %w (last error: %v)", serverID, ipVersion, waitCtx.Err(), lastErr)
		case <-ticker.C:
		}
	}
}

func pickIPByVersion(ips []string, ipVersion int) string {
	for _, raw := range ips {
		parsed := net.ParseIP(raw)
		if parsed == nil {
			continue
		}
		if ipVersion == 6 && parsed.To4() == nil {
			return raw
		}
		if ipVersion != 6 && parsed.To4() != nil {
			return raw
		}
	}
	return ""
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random suffix: %w", err)
	}
	return hex.EncodeToString(b), nil
}
