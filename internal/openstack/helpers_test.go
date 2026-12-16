package openstack

import "testing"

func TestExtractServerIP(t *testing.T) {
	addresses := map[string]any{
		"private-net": []any{
			map[string]any{"addr": "10.0.0.12", "version": float64(4), "OS-EXT-IPS:type": "fixed"},
			map[string]any{"addr": "203.0.113.45", "version": float64(4), "OS-EXT-IPS:type": "floating"},
			map[string]any{"addr": "2001:db8::12", "version": float64(6), "OS-EXT-IPS:type": "fixed"},
		},
	}

	cases := []struct {
		name          string
		netName       string
		ipVersion     int
		preferPrivate bool
		want          string
	}{
		{"prefers floating IPv4 by default", "private-net", 4, false, "203.0.113.45"},
		{"prefers fixed IPv4 when preferPrivate", "private-net", 4, true, "10.0.0.12"},
		{"selects IPv6 when requested", "private-net", 6, false, "2001:db8::12"},
		{"works without netName", "", 4, false, "203.0.113.45"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ExtractServerIP(addresses, tc.netName, tc.ipVersion, tc.preferPrivate)
			if err != nil {
				t.Fatalf("ExtractServerIP error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("ExtractServerIP = %q, want %q", got, tc.want)
			}
		})
	}

	privateOnly := map[string]any{
		"ci-net": []any{
			map[string]any{"addr": "192.168.10.5", "version": float64(4), "OS-EXT-IPS:type": "fixed"},
		},
	}
	got, err := ExtractServerIP(privateOnly, "ci-net", 4, false)
	if err != nil || got != "192.168.10.5" {
		t.Fatalf("private-only ExtractServerIP = (%q, %v), want (192.168.10.5, nil)", got, err)
	}
}

func TestResolveAvailabilityAndMicroversion(t *testing.T) {
	if a, err := ResolveAvailability(""); err != nil || a != "public" {
		t.Fatalf("ResolveAvailability(\"\") = (%q, %v)", a, err)
	}
	if a, err := ResolveAvailability("internal"); err != nil || a != "internal" {
		t.Fatalf("ResolveAvailability(\"internal\") = (%q, %v)", a, err)
	}
	if _, err := ResolveAvailability("bogus"); err == nil {
		t.Fatal("expected error for invalid endpoint type")
	}

	mv, err := MaxMicroversion("", "2.52", "2.67", "2.72")
	if err != nil || mv != "2.72" {
		t.Fatalf("MaxMicroversion = (%q, %v), want (2.72, nil)", mv, err)
	}
	if _, err := MaxMicroversion("2.72", "invalid"); err == nil {
		t.Fatal("expected error for invalid microversion")
	}
}
