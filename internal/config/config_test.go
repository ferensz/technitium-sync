package config

import (
	"reflect"
	"strings"
	"testing"
)

func valid() map[string]any {
	return map[string]any{
		KeyURL:            "http://dns.lan:5380",
		KeyToken:          "secret",
		KeyZones:          []any{"Example.com.", "lan.example.org", "example.com", " "},
		KeyTargetIPv4:     "192.168.1.10",
		KeyTargetIPv6:     "2001:0db8::0001",
		KeyTTL:            float64(600),
		KeyConflictPolicy: "takeover",
		KeyOwnerID:        "edge-1",
		KeyDryRun:         true,
		KeyTLSSkipVerify:  true,
	}
}

func TestParseValid(t *testing.T) {
	s, err := Parse(valid())
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{
		URL:            "http://dns.lan:5380",
		Token:          "secret",
		TLSSkipVerify:  true,
		Zones:          []string{"example.com", "lan.example.org"},
		TargetIPv4:     "192.168.1.10",
		TargetIPv6:     "2001:db8::1",
		TTL:            600,
		ConflictPolicy: PolicyTakeover,
		OwnerID:        "edge-1",
		DryRun:         true,
	}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("got  %+v\nwant %+v", s, want)
	}
}

func TestParseDefaults(t *testing.T) {
	raw := valid()
	delete(raw, KeyTargetIPv6)
	delete(raw, KeyTTL)
	delete(raw, KeyConflictPolicy)
	delete(raw, KeyOwnerID)
	delete(raw, KeyDryRun)
	s, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if s.TTL != DefaultTTL || s.ConflictPolicy != PolicySkip || s.OwnerID != "" || s.DryRun || s.TargetIPv6 != "" {
		t.Errorf("defaults not applied: %+v", s)
	}
}

func TestSameEndpoint(t *testing.T) {
	tests := []struct {
		name        string
		left, right string
		want        bool
	}{
		{"default HTTP port", " http://DNS.test:80/ ", "http://dns.test", true},
		{"default HTTPS port", "HTTPS://DNS.test:443/base/", "https://dns.test/base", true},
		{"query and fragment", "https://dns.test/base?ignored=yes#fragment", "https://dns.test/base", true},
		{"scheme", "http://dns.test:443", "https://dns.test:443", false},
		{"host", "https://dns.test", "https://other.test", false},
		{"distinct IDN", "https://İ.test", "https://i.test", false},
		{"port", "https://dns.test:5380", "https://dns.test:5381", false},
		{"path case", "https://dns.test/Base", "https://dns.test/base", false},
		{"dot segment", "https://dns.test/proxy/../base", "https://dns.test/base", false},
		{"escaped separator", "https://dns.test/proxy%2Fbase", "https://dns.test/proxy/base", false},
		{"IPv6 spelling", "https://[2001:0db8::1]:443/base", "https://[2001:db8::1]/base", true},
		{"IPv6 scope", "https://[fe80::1%25LAN]", "https://[fe80::1%25lan]", false},
		{"credentials", "https://user@dns.test", "https://dns.test", false},
		{"invalid URL", "dns.test", "dns.test", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SameEndpoint(tt.left, tt.right); got != tt.want {
				t.Errorf("SameEndpoint(%q, %q) = %t, want %t", tt.left, tt.right, got, tt.want)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]func(map[string]any){
		"missing url":    func(m map[string]any) { delete(m, KeyURL) },
		"bad url":        func(m map[string]any) { m[KeyURL] = "dns.lan:5380" },
		"missing token":  func(m map[string]any) { m[KeyToken] = "" },
		"redacted token": func(m map[string]any) { m[KeyToken] = RedactedSecret },
		"no zones":       func(m map[string]any) { m[KeyZones] = []any{} },
		"bad zone":       func(m map[string]any) { m[KeyZones] = []any{"*.example.com"} },
		"missing ipv4":   func(m map[string]any) { delete(m, KeyTargetIPv4) },
		"ipv6 as ipv4":   func(m map[string]any) { m[KeyTargetIPv4] = "2001:db8::1" },
		"ipv4 as ipv6":   func(m map[string]any) { m[KeyTargetIPv6] = "10.0.0.1" },
		"bad ttl":        func(m map[string]any) { m[KeyTTL] = float64(0) },
		"fractional ttl": func(m map[string]any) { m[KeyTTL] = 1.5 },
		"bad policy":     func(m map[string]any) { m[KeyConflictPolicy] = "yolo" },
		"bad owner":      func(m map[string]any) { m[KeyOwnerID] = "a;b" },
		"long owner":     func(m map[string]any) { m[KeyOwnerID] = strings.Repeat("x", 65) },
	}
	for name, mutate := range cases {
		raw := valid()
		mutate(raw)
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestParseKeepsPartialValues(t *testing.T) {
	raw := valid()
	raw[KeyTargetIPv4] = "nope"
	s, err := Parse(raw)
	if err == nil {
		t.Fatal("expected error")
	}
	if s.URL == "" || len(s.Zones) != 2 {
		t.Errorf("partial values lost: %+v", s)
	}
}

func TestZonesFromString(t *testing.T) {
	zones, errs := NormalizeZones(list("b.example.com, a.example.com\nb.example.com"))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if !reflect.DeepEqual(zones, []string{"a.example.com", "b.example.com"}) {
		t.Errorf("zones = %v", zones)
	}
}
