package openstack

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/utils/v2/openstack/clientconfig"
)

func TestOpenStack_PollingRetriesFloatingIPGuardsAndProjectCheck(t *testing.T) {
	var (
		pollCalls     atomic.Int32
		deleteGetCall atomic.Int32
		fipUpdates    atomic.Int32
		gotCreateBody map[string]any
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/auth/tokens":
			w.Header().Set("X-Subject-Token", "tok-1")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{
				"token": {
					"expires_at": "2099-01-01T00:00:00Z",
					"project": {"id": "proj-real"},
					"catalog": [
						{"type": "compute", "endpoints": [
							{"interface": "public", "region_id": "ru-9", "url": "%s/compute/v2.1/proj-real"},
							{"interface": "public", "region_id": "ru-7", "url": "%s/compute-r7/v2.1/proj-real"}
						]},
						{"type": "network", "endpoints": [
							{"interface": "public", "region_id": "ru-9", "url": "%s/network/v2.0"}
						]}
					]
				}
			}`, srv.URL, srv.URL, srv.URL)

		case r.Method == http.MethodPost && r.URL.Path == "/compute/v2.1/proj-real/servers":
			_ = json.NewDecoder(r.Body).Decode(&gotCreateBody)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"server":{"id":"srv-99"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/compute/v2.1/proj-real/servers/srv-99":
			n := pollCalls.Add(1)
			if n <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"temporary 503"}`))
				return
			}
			_, _ = w.Write([]byte(`{"server":{"id":"srv-99","status":"ACTIVE"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/compute/v2.1/proj-real/servers/srv-del":
			if deleteGetCall.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"server":{"id":"srv-del","status":"ACTIVE"}}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)

		case r.Method == http.MethodGet && r.URL.Path == "/network/v2.0/floatingips/fip-busy":
			_, _ = w.Write([]byte(`{"floatingip":{"id":"fip-busy","floating_ip_address":"198.51.100.5","port_id":"port-other"}}`))

		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/network/v2.0/floatingips/"):
			fipUpdates.Add(1)
			_, _ = w.Write([]byte(`{"floatingip":{"id":"fip-busy"}}`))

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()

	// M5: multi-region catalog without Region must fail explicitly.
	_, err := NewClient(ctx, Config{
		AuthURL:                     srv.URL + "/v3",
		ApplicationCredentialID:     "id",
		ApplicationCredentialSecret: "sec",
	})
	if err == nil || !strings.Contains(err.Error(), "multiple compute regions") {
		t.Fatalf("expected multi-region error, got %v", err)
	}

	// H2: ExpectedProjectID mismatch must fail explicitly.
	_, err = NewClient(ctx, Config{
		AuthURL:                     srv.URL + "/v3",
		ApplicationCredentialID:     "id",
		ApplicationCredentialSecret: "sec",
		Region:                      "ru-9",
		ExpectedProjectID:           "proj-different",
	})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected project mismatch error, got %v", err)
	}

	// Valid client in ru-9.
	client, err := NewClient(ctx, Config{
		AuthURL:                     srv.URL + "/v3",
		ApplicationCredentialID:     "id",
		ApplicationCredentialSecret: "sec",
		Region:                      "ru-9",
		ExpectedProjectID:           "proj-real",
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	// Verify full CreateServer payload fields.
	_, err = client.CreateServer(ctx, CreateServerOptions{
		Name:                "worker-1",
		FlavorID:            "flv-1",
		ImageID:             "img-1",
		BootFromVolume:      true,
		VolumeSize:          25,
		VolumeType:          "ceph-ssd",
		DeleteOnTermination: true,
		NetworkID:           "net-1",
		KeyName:             "dm-1234",
		Tags:                []string{"preemptible"},
		Metadata:            map[string]string{"docker-machine-uid": "1234"},
	})
	if err != nil {
		t.Fatalf("CreateServer failed: %v", err)
	}
	sb := gotCreateBody["server"].(map[string]any)
	if sb["key_name"] != "dm-1234" {
		t.Fatalf("key_name = %v, want dm-1234", sb["key_name"])
	}
	bdm := sb["block_device_mapping_v2"].([]any)[0].(map[string]any)
	if bdm["volume_type"] != "ceph-ssd" || bdm["delete_on_termination"] != true || bdm["volume_size"] != float64(25) {
		t.Fatalf("unexpected BDM payload: %+v", bdm)
	}

	// M1: WaitForServerStatus recovers from transient 503 responses.
	active, err := client.WaitForServerStatus(ctx, "srv-99", "ACTIVE", time.Millisecond)
	if err != nil || active.Status != "ACTIVE" {
		t.Fatalf("WaitForServerStatus after transient 503 = (%+v, %v)", active, err)
	}

	// M9: WaitForServerDeleted finishes on 404.
	if err := client.WaitForServerDeleted(ctx, "srv-del", time.Millisecond); err != nil {
		t.Fatalf("WaitForServerDeleted failed: %v", err)
	}

	// M3: AssociateFloatingIP rejects already-attached FIP, DisassociateFloatingIP skips wrong port.
	if _, err := client.AssociateFloatingIP(ctx, "fip-busy", "port-ours"); err == nil {
		t.Fatal("expected error associating busy floating IP")
	}
	if err := client.DisassociateFloatingIP(ctx, "fip-busy", "port-ours"); err != nil {
		t.Fatalf("DisassociateFloatingIP on reassigned port should no-op, got %v", err)
	}
	if fipUpdates.Load() != 0 {
		t.Fatalf("expected 0 PUT updates on reassigned FIP, got %d", fipUpdates.Load())
	}
}

func TestNormalizeMicroversion_OpenRCValues(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{"2", ""},
		{"2.0", ""},
		{"2.72", "2.72"},
		{"2.latest", "latest"},
		{"latest", "latest"},
	} {
		got, err := NormalizeMicroversion(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeMicroversion(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	if got, err := MaxMicroversion("2", "2.52", "2.67"); err != nil || got != "2.67" {
		t.Fatalf("MaxMicroversion = (%q, %v), want (2.67, nil)", got, err)
	}
	if got, err := MaxMicroversion("2.52", "2.latest"); err != nil || got != "latest" {
		t.Fatalf("MaxMicroversion with 2.latest = (%q, %v), want (latest, nil)", got, err)
	}
	if _, err := NormalizeMicroversion("3.0"); err == nil {
		t.Fatal("expected error for non-2 major microversion")
	}
}

func TestClientSideFilters_IgnoreUnfilteredServerResponses(t *testing.T) {
	var gotServerNameQuery string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/auth/tokens":
			w.Header().Set("X-Subject-Token", "tok-1")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{
				"token": {
					"expires_at": "2099-01-01T00:00:00Z",
					"project": {"id": "proj-real"},
					"catalog": [
						{"type": "compute", "endpoints": [{"interface": "public", "region_id": "ru-9", "url": "%s/compute/v2.1/proj-real"}]},
						{"type": "image", "endpoints": [{"interface": "public", "region_id": "ru-9", "url": "%s/image/v2"}]},
						{"type": "network", "endpoints": [{"interface": "public", "region_id": "ru-9", "url": "%s/network/v2.0"}]}
					]
				}
			}`, srv.URL, srv.URL, srv.URL)

		case r.Method == http.MethodGet && r.URL.Path == "/network/v2.0/floatingips":
			// Intentionally ignore query filters and return unrelated + matching records.
			_, _ = w.Write([]byte(`{"floatingips":[
				{"id":"fip-bastion","floating_ip_address":"198.51.100.1","description":"bastion-prod","port_id":"port-bastion"},
				{"id":"fip-ours","floating_ip_address":"198.51.100.2","description":"docker-machine-uid:match-uid","port_id":""}
			]}`))

		case r.Method == http.MethodPut && r.URL.Path == "/network/v2.0/floatingips/fip-ours":
			_, _ = w.Write([]byte(`{"floatingip":{"id":"fip-ours","floating_ip_address":"198.51.100.2","port_id":"port-ours"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/network/v2.0/ports":
			_, _ = w.Write([]byte(`{"ports":[
				{"id":"port-other","device_id":"srv-other","network_id":"net-1","fixed_ips":[{"ip_address":"10.0.0.1"}]},
				{"id":"port-wrong-net","device_id":"srv-ours","network_id":"net-2","fixed_ips":[{"ip_address":"10.0.2.5"}]},
				{"id":"port-ours","device_id":"srv-ours","network_id":"net-1","fixed_ips":[{"ip_address":"10.0.1.5"}]}
			]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/network/v2.0/networks":
			_, _ = w.Write([]byte(`{"networks":[
				{"id":"net-other","name":"private-net-extra"},
				{"id":"net-ours","name":"private-net"}
			]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/image/v2/images":
			_, _ = w.Write([]byte(`{"images":[
				{"id":"img-queued","name":"Ubuntu 24.04","status":"queued"},
				{"id":"img-other","name":"Ubuntu 24.04 Old","status":"active"},
				{"id":"img-ours","name":"Ubuntu 24.04","status":"active"}
			]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/compute/v2.1/proj-real/flavors/detail":
			_, _ = w.Write([]byte(`{"flavors":[
				{"id":"flv-a","name":"dup-flavor"},
				{"id":"flv-b","name":"dup-flavor"},
				{"id":"flv-ok","name":"unique-flavor"}
			]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/compute/v2.1/proj-real/servers/detail":
			gotServerNameQuery = r.URL.Query().Get("name")
			_, _ = w.Write([]byte(`{"servers":[
				{"id":"srv-10","name":"runner-1.prod","metadata":{"docker-machine-uid":"other"}},
				{"id":"srv-11","name":"runner-1.prod","metadata":{"docker-machine-uid":"match-uid"}}
			]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/compute/v2.1/proj-real/servers":
			w.WriteHeader(http.StatusNotAcceptable)
			_, _ = w.Write([]byte(`{"computeFault":{"message":"Version 2.72 is not supported"}}`))

		case r.Method == http.MethodGet && r.URL.Path == "/compute/v2.1/proj-real/servers/srv-expired":
			_, _ = w.Write([]byte(`{"server":{"id":"srv-expired","status":"EXPIRED"}}`))

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()

	// M1: explicit ProjectID mismatch during Application Credential auth must fail.
	if _, err := NewClient(ctx, Config{
		AuthURL:                     srv.URL + "/v3",
		ApplicationCredentialID:     "ac-id",
		ApplicationCredentialSecret: "ac-sec",
		ProjectID:                   "proj-wrong",
	}); err == nil || !strings.Contains(err.Error(), "does not match requested --openstack-project-id") {
		t.Fatalf("expected project ID mismatch error for AC auth, got %v", err)
	}

	client, err := NewClient(ctx, Config{
		AuthURL:                     srv.URL + "/v3",
		ApplicationCredentialID:     "ac-id",
		ApplicationCredentialSecret: "ac-sec",
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	// H1: non-matching description must return ErrNotFound even when Neutron ignores filter.
	if fip, err := client.FindFloatingIPByDescription(ctx, "docker-machine-uid:missing"); !IsNotFound(err) {
		t.Fatalf("expected ErrNotFound for unrelated FIPs, got (%+v, %v)", fip, err)
	}
	fip, err := client.FindFloatingIPByDescription(ctx, "docker-machine-uid:match-uid")
	if err != nil || fip.ID != "fip-ours" {
		t.Fatalf("FindFloatingIPByDescription = (%+v, %v), want fip-ours", fip, err)
	}

	// L1: GetServerPort, AssociateFloatingIP, ResolveNetworkID, ResolveImageID filter client-side.
	port, err := client.GetServerPort(ctx, "srv-ours", "net-1")
	if err != nil || port.ID != "port-ours" {
		t.Fatalf("GetServerPort = (%+v, %v), want port-ours", port, err)
	}
	assoc, err := client.AssociateFloatingIP(ctx, "198.51.100.2", "port-ours")
	if err != nil || assoc.ID != "fip-ours" {
		t.Fatalf("AssociateFloatingIP = (%+v, %v), want fip-ours", assoc, err)
	}
	netID, err := client.ResolveNetworkID(ctx, "", "private-net")
	if err != nil || netID != "net-ours" {
		t.Fatalf("ResolveNetworkID = (%q, %v), want net-ours", netID, err)
	}
	imgID, err := client.ResolveImageID(ctx, "", "Ubuntu 24.04")
	if err != nil || imgID != "img-ours" {
		t.Fatalf("ResolveImageID = (%q, %v), want img-ours", imgID, err)
	}

	// L1: FindServerByMetadata anchors regex and matches exact metadata.
	foundSrv, err := client.FindServerByMetadata(ctx, "runner-1.prod", "docker-machine-uid", "match-uid")
	if err != nil || foundSrv.ID != "srv-11" {
		t.Fatalf("FindServerByMetadata = (%+v, %v), want srv-11", foundSrv, err)
	}
	if gotServerNameQuery != `^runner-1\.prod$` {
		t.Fatalf("Nova name regex query = %q, want ^runner-1\\.prod$", gotServerNameQuery)
	}

	// L4: HTTP 406 on CreateServer includes microversion hint.
	_, err = client.CreateServer(ctx, CreateServerOptions{
		Name:         "w1",
		FlavorID:     "flv-1",
		ImageID:      "img-ours",
		Microversion: "2.72",
	})
	if err == nil || !strings.Contains(err.Error(), "microversion") {
		t.Fatalf("expected 406 microversion hint, got %v", err)
	}

	// L3: WaitForServerStatus fails fast on terminal EXPIRED state.
	if _, err := client.WaitForServerStatus(ctx, "srv-expired", "ACTIVE", time.Millisecond); err == nil || !strings.Contains(err.Error(), "EXPIRED") {
		t.Fatalf("expected fast EXPIRED error, got %v", err)
	}

	// M2: ResolveFlavorID handles exact match, ambiguity, and missing flavor.
	if id, err := client.ResolveFlavorID(ctx, "", "unique-flavor"); err != nil || id != "flv-ok" {
		t.Fatalf("ResolveFlavorID unique = (%q, %v), want (flv-ok, nil)", id, err)
	}
	if _, err := client.ResolveFlavorID(ctx, "", "dup-flavor"); !errors.Is(err, ErrMultipleFound) {
		t.Fatalf("expected ErrMultipleFound for duplicate flavor, got %v", err)
	}
	if _, err := client.ResolveFlavorID(ctx, "", "no-such-flavor"); !IsNotFound(err) {
		t.Fatalf("expected ErrNotFound for missing flavor, got %v", err)
	}
}

func TestMergeAuthInfo_SymmetricOverrides(t *testing.T) {
	// Password override on top of AC + Token clouds.yaml clears AC and Token.
	baseAC := &clientconfig.AuthInfo{
		AuthURL:                     "https://cloud.example/v3",
		Token:                       "stale-token",
		ApplicationCredentialID:     "ac-id",
		ApplicationCredentialSecret: "ac-sec",
		ProjectID:                   "proj-yaml-id",
		UserID:                      "user-yaml-id",
	}
	m := mergeAuthInfo(baseAC, Config{
		Username:    "alice",
		Password:    "secret",
		ProjectName: "ci-project",
	})
	if m.Token != "" || m.ApplicationCredentialID != "" || m.ApplicationCredentialSecret != "" {
		t.Fatalf("expected AC and Token cleared on password override, got %+v", m)
	}
	if m.ProjectID != "" || m.ProjectName != "ci-project" {
		t.Fatalf("expected ProjectID cleared when ProjectName overrides, got id=%q name=%q", m.ProjectID, m.ProjectName)
	}
	if m.UserID != "" || m.Username != "alice" {
		t.Fatalf("expected UserID cleared when Username overrides, got id=%q name=%q", m.UserID, m.Username)
	}

	// AC ID override on top of password + AC name clouds.yaml clears password, username, AC name, token.
	basePass := &clientconfig.AuthInfo{
		AuthURL:                   "https://cloud.example/v3",
		Token:                     "stale-token",
		Username:                  "bob",
		Password:                  "old-pass",
		ApplicationCredentialName: "old-ac-name",
	}
	m2 := mergeAuthInfo(basePass, Config{
		ApplicationCredentialID:     "new-ac-id",
		ApplicationCredentialSecret: "new-ac-sec",
	})
	if m2.Token != "" || m2.Password != "" || m2.Username != "" || m2.ApplicationCredentialName != "" {
		t.Fatalf("expected password/user/old AC name/token cleared on AC ID override, got %+v", m2)
	}
	if m2.ApplicationCredentialID != "new-ac-id" || m2.ApplicationCredentialSecret != "new-ac-sec" {
		t.Fatalf("expected new AC preserved, got %+v", m2)
	}
}

func TestIsTransient_NarrowsURLErrors(t *testing.T) {
	tlsErr := &url.Error{Op: "Get", URL: "https://cloud.example", Err: x509.UnknownAuthorityError{}}
	if IsTransient(tlsErr) {
		t.Fatal("x509 TLS error wrapped in *url.Error must not be transient")
	}
	if IsTransient(context.DeadlineExceeded) || IsTransient(context.Canceled) {
		t.Fatal("context cancellation/deadline must not be transient")
	}
	if !IsTransient(&url.Error{Op: "Get", URL: "https://cloud.example", Err: syscall.ECONNRESET}) {
		t.Fatal("ECONNRESET must be transient")
	}
	if !IsTransient(io.ErrUnexpectedEOF) {
		t.Fatal("ErrUnexpectedEOF must be transient")
	}
	if !IsTransient(gophercloud.ErrUnexpectedResponseCode{Actual: http.StatusServiceUnavailable}) {
		t.Fatal("HTTP 503 must be transient")
	}
	if IsTransient(errors.New("plain error")) {
		t.Fatal("plain error must not be transient")
	}
}

func TestBuildHTTPClient_TLSAndRetryAfter(t *testing.T) {
	hc, err := buildHTTPClient(&clientconfig.Cloud{}, Config{Insecure: true, HTTPTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("buildHTTPClient(Insecure) failed: %v", err)
	}
	tr, ok := hc.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil || !tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("expected InsecureSkipVerify=true, got %+v", tr)
	}
	if hc.Timeout != 10*time.Second {
		t.Fatalf("Timeout = %v, want 10s", hc.Timeout)
	}

	if _, err := buildHTTPClient(&clientconfig.Cloud{}, Config{CACert: "/nonexistent/ca.pem"}); err == nil {
		t.Fatal("expected error for missing CACert path")
	}

	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	if d, ok := parseRetryAfter("5", now); !ok || d != 5*time.Second {
		t.Fatalf("parseRetryAfter(5) = (%v, %v), want (5s, true)", d, ok)
	}
	if d, ok := parseRetryAfter("999", now); !ok || d != 60*time.Second {
		t.Fatalf("parseRetryAfter(999) should cap at 60s, got (%v, %v)", d, ok)
	}
	httpDate := now.Add(12 * time.Second).Format(http.TimeFormat)
	if d, ok := parseRetryAfter(httpDate, now); !ok || d != 12*time.Second {
		t.Fatalf("parseRetryAfter(HTTP-date) = (%v, %v), want (12s, true)", d, ok)
	}
	if _, ok := parseRetryAfter("invalid", now); ok {
		t.Fatal("expected ok=false for invalid Retry-After")
	}
}
