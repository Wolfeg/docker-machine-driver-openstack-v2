package openstack

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gophercloud/gophercloud/v2"
	gcopenstack "github.com/gophercloud/gophercloud/v2/openstack"
	tokens3 "github.com/gophercloud/gophercloud/v2/openstack/identity/v3/tokens"
	"github.com/gophercloud/utils/v2/openstack/clientconfig"
)

const (
	defaultHTTPTimeout = 60 * time.Second
	maxBackoffRetries  = 5
	noEnvPrefix        = "DOCKER_MACHINE_OPENSTACK_V2_NO_ENV_"
	driverUserAgent    = "docker-machine-driver-openstack-v2"
)

// GophercloudClient implements Client using github.com/gophercloud/gophercloud/v2.
type GophercloudClient struct {
	provider     *gophercloud.ProviderClient
	endpointOpts gophercloud.EndpointOpts
	resolved     ResolvedContext

	mu      sync.Mutex
	compute *gophercloud.ServiceClient
	image   *gophercloud.ServiceClient
	network *gophercloud.ServiceClient
}

// NewClient authenticates against Keystone v3 (using clouds.yaml and/or explicit Config)
// and prepares lazy Nova v2, Glance v2, and Neutron v2 service clients.
func NewClient(ctx context.Context, cfg Config) (*GophercloudClient, error) {
	cloud := new(clientconfig.Cloud)
	if cfg.Cloud != "" {
		loaded, err := clientconfig.GetCloudFromYAML(&clientconfig.ClientOpts{
			Cloud: cfg.Cloud,
		})
		if err != nil {
			return nil, fmt.Errorf("load cloud %q from clouds.yaml: %w", cfg.Cloud, err)
		}
		cloud = loaded
	}

	authInfo := mergeAuthInfo(cloud.AuthInfo, cfg)
	ao, err := clientconfig.AuthOptions(&clientconfig.ClientOpts{
		EnvPrefix: noEnvPrefix,
		AuthInfo:  authInfo,
	})
	if err != nil {
		return nil, fmt.Errorf("build openstack auth options: %w", err)
	}
	if ao.TokenID == "" {
		ao.AllowReauth = true
	}

	region := firstNonEmpty(cfg.Region, cloud.RegionName)
	endpointType := firstNonEmpty(cfg.EndpointType, cloud.EndpointType, cloud.Interface)
	availability, err := ResolveAvailability(endpointType)
	if err != nil {
		return nil, err
	}

	httpClient, err := buildHTTPClient(cloud, cfg)
	if err != nil {
		return nil, err
	}

	provider, err := gcopenstack.NewClient(ao.IdentityEndpoint)
	if err != nil {
		return nil, fmt.Errorf("init openstack provider client: %w", err)
	}
	provider.HTTPClient = *httpClient
	provider.UserAgent.Prepend(driverUserAgent)
	provider.MaxBackoffRetries = maxBackoffRetries
	provider.RetryBackoffFunc = exponentialBackoff

	if err := gcopenstack.Authenticate(ctx, provider, *ao); err != nil {
		return nil, fmt.Errorf("authenticate with openstack identity: %w", err)
	}

	projectID, catalogRegions := inspectAuthResult(provider.GetAuthResult(), availability)
	if cfg.ProjectID != "" && projectID != "" && cfg.ProjectID != projectID {
		return nil, fmt.Errorf("authenticated OpenStack project %q does not match requested --openstack-project-id %q (Application Credentials are bound to a single project)",
			projectID, cfg.ProjectID)
	}
	if cfg.ExpectedProjectID != "" && projectID != "" && cfg.ExpectedProjectID != projectID {
		return nil, fmt.Errorf("authenticated OpenStack project %q does not match machine project %q (check clouds.yaml or credentials)",
			projectID, cfg.ExpectedProjectID)
	}

	if region == "" {
		switch len(catalogRegions) {
		case 1:
			region = catalogRegions[0]
		case 0:
			// Single-endpoint catalog without explicit region metadata.
		default:
			return nil, fmt.Errorf("multiple compute regions found in service catalog [%s]: specify --openstack-region or region_name in clouds.yaml",
				strings.Join(catalogRegions, ", "))
		}
	}

	return &GophercloudClient{
		provider: provider,
		endpointOpts: gophercloud.EndpointOpts{
			Region:       region,
			Availability: availability,
		},
		resolved: ResolvedContext{
			Region:       region,
			EndpointType: string(availability),
			ProjectID:    projectID,
		},
	}, nil
}

// ResolvedContext returns the effective region, endpoint interface, and authenticated project ID.
func (c *GophercloudClient) ResolvedContext() ResolvedContext {
	return c.resolved
}

func inspectAuthResult(res gophercloud.AuthResult, availability gophercloud.Availability) (string, []string) {
	v3Res, ok := res.(tokens3.CreateResult)
	if !ok {
		return "", nil
	}

	var projectID string
	if proj, err := v3Res.ExtractProject(); err == nil && proj != nil {
		projectID = proj.ID
	}

	catalog, err := v3Res.ExtractServiceCatalog()
	if err != nil || catalog == nil {
		return projectID, nil
	}

	seen := make(map[string]struct{})
	for _, entry := range catalog.Entries {
		if entry.Type != "compute" {
			continue
		}
		for _, ep := range entry.Endpoints {
			if gophercloud.Availability(ep.Interface) != availability {
				continue
			}
			r := firstNonEmpty(ep.RegionID, ep.Region)
			if r != "" {
				seen[r] = struct{}{}
			}
		}
	}

	regions := make([]string, 0, len(seen))
	for r := range seen {
		regions = append(regions, r)
	}
	sort.Strings(regions)
	return projectID, regions
}

func exponentialBackoff(ctx context.Context, respErr *gophercloud.ErrUnexpectedResponseCode, _ error, retries uint) error {
	delay := time.Second << min(retries, 4)
	if respErr != nil {
		if ra, ok := parseRetryAfter(respErr.ResponseHeader.Get("Retry-After"), time.Now()); ok {
			delay = ra
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func parseRetryAfter(header string, now time.Time) (time.Duration, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, false
	}
	const maxRetryAfter = 60 * time.Second
	if secs, err := strconv.Atoi(header); err == nil {
		if secs <= 0 {
			return 0, false
		}
		return min(time.Duration(secs)*time.Second, maxRetryAfter), true
	}
	if t, err := http.ParseTime(header); err == nil {
		if d := t.Sub(now); d > 0 {
			return min(d, maxRetryAfter), true
		}
	}
	return 0, false
}

func (c *GophercloudClient) computeClient() (*gophercloud.ServiceClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.compute != nil {
		return c.compute, nil
	}
	sc, err := gcopenstack.NewComputeV2(c.provider, c.endpointOpts)
	if err != nil {
		return nil, fmt.Errorf("init compute v2 client (region=%q, availability=%q): %w",
			c.endpointOpts.Region, c.endpointOpts.Availability, err)
	}
	c.compute = sc
	return sc, nil
}

func (c *GophercloudClient) imageClient() (*gophercloud.ServiceClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.image != nil {
		return c.image, nil
	}
	sc, err := gcopenstack.NewImageV2(c.provider, c.endpointOpts)
	if err != nil {
		return nil, fmt.Errorf("init image v2 client (region=%q, availability=%q): %w",
			c.endpointOpts.Region, c.endpointOpts.Availability, err)
	}
	c.image = sc
	return sc, nil
}

func (c *GophercloudClient) networkClient() (*gophercloud.ServiceClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.network != nil {
		return c.network, nil
	}
	sc, err := gcopenstack.NewNetworkV2(c.provider, c.endpointOpts)
	if err != nil {
		return nil, fmt.Errorf("init network v2 client (region=%q, availability=%q): %w",
			c.endpointOpts.Region, c.endpointOpts.Availability, err)
	}
	c.network = sc
	return sc, nil
}

func mergeAuthInfo(base *clientconfig.AuthInfo, cfg Config) *clientconfig.AuthInfo {
	merged := new(clientconfig.AuthInfo)
	if base != nil {
		*merged = *base
	}
	merged.AuthURL = firstNonEmpty(cfg.AuthURL, merged.AuthURL)
	merged.Username = firstNonEmpty(cfg.Username, merged.Username)
	merged.UserID = firstNonEmpty(cfg.UserID, merged.UserID)
	merged.Password = firstNonEmpty(cfg.Password, merged.Password)
	merged.ApplicationCredentialID = firstNonEmpty(cfg.ApplicationCredentialID, merged.ApplicationCredentialID)
	merged.ApplicationCredentialName = firstNonEmpty(cfg.ApplicationCredentialName, merged.ApplicationCredentialName)
	merged.ApplicationCredentialSecret = firstNonEmpty(cfg.ApplicationCredentialSecret, merged.ApplicationCredentialSecret)
	merged.ProjectID = firstNonEmpty(cfg.ProjectID, merged.ProjectID)
	merged.ProjectName = firstNonEmpty(cfg.ProjectName, merged.ProjectName)
	merged.DomainID = firstNonEmpty(cfg.DomainID, merged.DomainID)
	merged.DomainName = firstNonEmpty(cfg.DomainName, merged.DomainName)
	merged.UserDomainID = firstNonEmpty(cfg.UserDomainID, merged.UserDomainID)
	merged.UserDomainName = firstNonEmpty(cfg.UserDomainName, merged.UserDomainName)
	merged.ProjectDomainID = firstNonEmpty(cfg.ProjectDomainID, merged.ProjectDomainID)
	merged.ProjectDomainName = firstNonEmpty(cfg.ProjectDomainName, merged.ProjectDomainName)

	// Clear conflicting inherited ID/Name pairs so CLI overrides always win over clouds.yaml.
	clearOpposite(&merged.ProjectID, &merged.ProjectName, cfg.ProjectID, cfg.ProjectName)
	clearOpposite(&merged.UserID, &merged.Username, cfg.UserID, cfg.Username)
	clearOpposite(&merged.DomainID, &merged.DomainName, cfg.DomainID, cfg.DomainName)
	clearOpposite(&merged.UserDomainID, &merged.UserDomainName, cfg.UserDomainID, cfg.UserDomainName)
	clearOpposite(&merged.ProjectDomainID, &merged.ProjectDomainName, cfg.ProjectDomainID, cfg.ProjectDomainName)

	hasACOverride := cfg.ApplicationCredentialID != "" || cfg.ApplicationCredentialName != "" || cfg.ApplicationCredentialSecret != ""
	hasPasswordOverride := cfg.Password != "" || cfg.Username != "" || cfg.UserID != ""

	// Any explicit credential override from CLI/env supersedes an inherited token from clouds.yaml.
	if hasACOverride || hasPasswordOverride {
		merged.Token = ""
	}

	// Avoid mixing inherited password and application credentials in either direction.
	switch {
	case cfg.ApplicationCredentialID != "":
		merged.Password = ""
		if cfg.ApplicationCredentialName == "" {
			merged.ApplicationCredentialName = ""
		}
		if cfg.Username == "" {
			merged.Username = ""
		}
		if cfg.UserID == "" {
			merged.UserID = ""
		}
	case cfg.ApplicationCredentialName != "":
		merged.Password = ""
		merged.ApplicationCredentialID = ""
	case cfg.Password != "" && !hasACOverride:
		merged.ApplicationCredentialID = ""
		merged.ApplicationCredentialName = ""
		merged.ApplicationCredentialSecret = ""
	}

	return merged
}

func clearOpposite(mergedID, mergedName *string, cfgID, cfgName string) {
	if cfgID != "" && cfgName == "" {
		*mergedName = ""
	} else if cfgName != "" && cfgID == "" {
		*mergedID = ""
	}
}

func buildHTTPClient(cloud *clientconfig.Cloud, cfg Config) (*http.Client, error) {
	tlsCloud := &clientconfig.Cloud{
		CACertFile:     firstNonEmpty(cfg.CACert, cloud.CACertFile),
		ClientCertFile: cloud.ClientCertFile,
		ClientKeyFile:  cloud.ClientKeyFile,
		Verify:         cloud.Verify,
	}
	if cfg.Insecure {
		v := false
		tlsCloud.Verify = &v
	}

	tlsCfg, err := clientconfig.PrepareTLSConfig(noEnvPrefix, tlsCloud)
	if err != nil {
		return nil, fmt.Errorf("configure TLS: %w", err)
	}

	timeout := cfg.HTTPTimeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}

	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
