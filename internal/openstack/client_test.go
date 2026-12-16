package openstack

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewClient_CloudsYAMLVersionedCatalogAndOperations(t *testing.T) {
	var (
		gotAuthPayload map[string]any
		gotCreateBody  map[string]any
		gotNovaHeader  string
		gotOSHeader    string
		gotGlancePath  string
		gotNeutronPath string
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/identity/v3/auth/tokens":
			_ = json.NewDecoder(r.Body).Decode(&gotAuthPayload)
			w.Header().Set("X-Subject-Token", "test-token")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{
				"token": {
					"expires_at": "2099-01-01T00:00:00Z",
					"catalog": [
						{
							"type": "compute",
							"name": "nova",
							"endpoints": [
								{"interface": "internal", "region_id": "ru-9", "url": "%s/internal-compute/v2.1/proj-1"},
								{"interface": "public", "region_id": "ru-7", "url": "%s/wrong-region/v2.1/proj-1"},
								{"interface": "public", "region_id": "ru-9", "url": "%s/compute/v2.1/proj-1"}
							]
						},
						{
							"type": "image",
							"name": "glance",
							"endpoints": [
								{"interface": "public", "region_id": "ru-9", "url": "%s/image/v2"}
							]
						},
						{
							"type": "network",
							"name": "neutron",
							"endpoints": [
								{"interface": "public", "region_id": "ru-9", "url": "%s/network/v2.0"}
							]
						}
					]
				}
			}`, srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)

		case r.Method == http.MethodGet && r.URL.Path == "/image/v2/images":
			gotGlancePath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"images":[{"id":"img-ubuntu","name":"Ubuntu 24.04","status":"active"}]}`))

		case r.Method == http.MethodGet && r.URL.Path == "/network/v2.0/networks":
			gotNeutronPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"networks":[{"id":"net-priv","name":"private-net"}]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/compute/v2.1/proj-1/servers":
			gotNovaHeader = r.Header.Get("X-OpenStack-Nova-API-Version")
			gotOSHeader = r.Header.Get("OpenStack-API-Version")
			_ = json.NewDecoder(r.Body).Decode(&gotCreateBody)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"server":{"id":"srv-123"}}`))

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/compute/v2.1/proj-1/"):
			w.WriteHeader(http.StatusNotFound)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/network/v2.0/floatingips/"):
			w.WriteHeader(http.StatusNotFound)

		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cloudsFile := filepath.Join(t.TempDir(), "clouds.yaml")
	yamlBody := fmt.Sprintf(`clouds:
  selectel-ci:
    auth_type: v3applicationcredential
    auth:
      auth_url: %s/identity/v3
      application_credential_id: app-cred-id
      application_credential_secret: app-cred-secret
    region_name: ru-9
    interface: public
`, srv.URL)
	if err := os.WriteFile(cloudsFile, []byte(yamlBody), 0o600); err != nil {
		t.Fatalf("write clouds.yaml: %v", err)
	}
	t.Setenv("OS_CLIENT_CONFIG_FILE", cloudsFile)

	ctx := context.Background()
	client, err := NewClient(ctx, Config{Cloud: "selectel-ci"})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	if gotAuthPayload == nil {
		t.Fatal("expected Keystone auth request")
	}

	imgID, err := client.ResolveImageID(ctx, "", "Ubuntu 24.04")
	if err != nil || imgID != "img-ubuntu" {
		t.Fatalf("ResolveImageID = (%q, %v), want (img-ubuntu, nil)", imgID, err)
	}
	if gotGlancePath != "/image/v2/images" {
		t.Fatalf("unexpected Glance path %q (double version?)", gotGlancePath)
	}

	netID, err := client.ResolveNetworkID(ctx, "", "private-net")
	if err != nil || netID != "net-priv" {
		t.Fatalf("ResolveNetworkID = (%q, %v), want (net-priv, nil)", netID, err)
	}
	if gotNeutronPath != "/network/v2.0/networks" {
		t.Fatalf("unexpected Neutron path %q (double version?)", gotNeutronPath)
	}

	created, err := client.CreateServer(ctx, CreateServerOptions{
		Name:                "runner-1",
		FlavorID:            "flv-1",
		ImageID:             imgID,
		BootFromVolume:      true,
		VolumeSize:          20,
		VolumeType:          "fast.ru-9a",
		DeleteOnTermination: true,
		NetworkID:           netID,
		Tags:                []string{"preemptible"},
		Metadata:            map[string]string{"env": "ci"},
		Microversion:        "2.72",
	})
	if err != nil || created.ID != "srv-123" {
		t.Fatalf("CreateServer = (%+v, %v)", created, err)
	}
	if gotNovaHeader != "2.72" && !strings.Contains(gotOSHeader, "2.72") {
		t.Fatalf("expected Nova microversion 2.72 header, got X-OpenStack-Nova-API-Version=%q OpenStack-API-Version=%q", gotNovaHeader, gotOSHeader)
	}
	srvBody, _ := gotCreateBody["server"].(map[string]any)
	if _, ok := srvBody["block_device_mapping_v2"]; !ok {
		t.Fatalf("expected block_device_mapping_v2 in create payload: %+v", srvBody)
	}
	if imgRef, _ := srvBody["imageRef"].(string); imgRef != "" {
		t.Fatalf("expected empty imageRef when booting from volume, got %q", imgRef)
	}

	// Verify 404 tolerance on delete operations.
	if err := client.DeleteServer(ctx, "srv-missing"); err != nil {
		t.Fatalf("DeleteServer 404 should succeed, got %v", err)
	}
	if err := client.DeleteKeyPair(ctx, "kp-missing"); err != nil {
		t.Fatalf("DeleteKeyPair 404 should succeed, got %v", err)
	}
	if err := client.DeleteFloatingIP(ctx, "fip-missing"); err != nil {
		t.Fatalf("DeleteFloatingIP 404 should succeed, got %v", err)
	}
}
