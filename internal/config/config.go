// Package config turns the settings map nginx-ui hands the plugin into a
// validated Settings value.
package config

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// Setting keys, as declared in plugin.json settings_schema.
const (
	KeyURL            = "technitium_url"
	KeyToken          = "api_token"
	KeyTLSSkipVerify  = "tls_skip_verify"
	KeyZones          = "zones"
	KeyTargetIPv4     = "target_ipv4"
	KeyTargetIPv6     = "target_ipv6"
	KeyTTL            = "ttl"
	KeyConflictPolicy = "conflict_policy"
	KeyOwnerID        = "owner_id"
	KeyDryRun         = "dry_run"
)

// Conflict policies.
const (
	PolicySkip     = "skip"
	PolicyTakeover = "takeover"
)

// Defaults.
const (
	DefaultTTL    = 300
	MaxOwnerIDLen = 64
)

// RedactedSecret is what nginx-ui sends instead of a stored secret.
const RedactedSecret = "__NGINX_UI_REDACTED__"

// Settings is the validated plugin configuration.
type Settings struct {
	URL            string
	Token          string
	TLSSkipVerify  bool
	Zones          []string
	TargetIPv4     string
	TargetIPv6     string
	TTL            int
	ConflictPolicy string
	OwnerID        string
	DryRun         bool
}

// Parse reads and validates the settings map. It always returns the values it
// could read, together with an error listing every problem found, so callers
// can still show a partially configured plugin.
func Parse(raw map[string]any) (Settings, error) {
	s := Connection(raw)
	s.TTL = DefaultTTL
	s.ConflictPolicy = PolicySkip
	var errs []error

	if s.URL == "" {
		errs = append(errs, errors.New("the Technitium URL is required"))
	} else if err := ValidateURL(s.URL); err != nil {
		errs = append(errs, err)
	}

	if s.Token == "" || s.Token == RedactedSecret {
		s.Token = ""
		errs = append(errs, errors.New("the Technitium API token is required"))
	}

	s.DryRun = boolean(raw[KeyDryRun])

	zones, zoneErrs := NormalizeZones(list(raw[KeyZones]))
	s.Zones = zones
	errs = append(errs, zoneErrs...)
	if len(zones) == 0 && len(zoneErrs) == 0 {
		errs = append(errs, errors.New("at least one managed zone is required"))
	}

	if v := strings.TrimSpace(str(raw[KeyTargetIPv4])); v == "" {
		errs = append(errs, errors.New("the target IPv4 address is required"))
	} else if ip, err := ParseIPv4(v); err != nil {
		errs = append(errs, err)
	} else {
		s.TargetIPv4 = ip
	}

	if v := strings.TrimSpace(str(raw[KeyTargetIPv6])); v != "" {
		if ip, err := ParseIPv6(v); err != nil {
			errs = append(errs, err)
		} else {
			s.TargetIPv6 = ip
		}
	}

	if v, ok := raw[KeyTTL]; ok && v != nil && v != "" {
		ttl, err := number(v)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("TTL: %w", err))
		case ttl < 1 || ttl > 604800:
			errs = append(errs, fmt.Errorf("TTL must be between 1 and 604800 seconds, got %d", ttl))
		default:
			s.TTL = ttl
		}
	}

	switch p := strings.TrimSpace(str(raw[KeyConflictPolicy])); p {
	case "":
	case PolicySkip, PolicyTakeover:
		s.ConflictPolicy = p
	default:
		errs = append(errs, fmt.Errorf("unknown conflict policy %q", p))
	}

	if v := strings.TrimSpace(str(raw[KeyOwnerID])); v != "" {
		if err := ValidateOwnerID(v); err != nil {
			errs = append(errs, err)
		} else {
			s.OwnerID = v
		}
	}

	return s, errors.Join(errs...)
}

// ValidateURL checks a Technitium base URL.
func ValidateURL(raw string) error {
	_, err := parseURL(raw)
	return err
}

func parseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("the Technitium URL must look like http://dns.example.lan:5380 and must not contain credentials")
	}
	return u, nil
}

// SameEndpoint compares the destinations of two valid Technitium base URLs.
func SameEndpoint(a, b string) bool {
	left, err := parseURL(a)
	if err != nil {
		return false
	}
	right, err := parseURL(b)
	return err == nil && normalizeEndpoint(left) == normalizeEndpoint(right)
}

type endpoint struct {
	scheme, host, port, path string
}

func normalizeEndpoint(u *url.URL) endpoint {
	host := u.Hostname()
	if addr, err := netip.ParseAddr(host); err == nil {
		// In particular, preserve the case of IPv6 interface names.
		host = addr.String()
	} else if !strings.Contains(host, ":") {
		// DNS folds ASCII case. Unicode case folding can merge different IDNs.
		host = strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + ('a' - 'A')
			}
			return r
		}, host)
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	// Technitium API paths are appended to the base path. Keep escaped
	// separators and dot segments distinct so a proxy can route them differently.
	return endpoint{u.Scheme, host, port, strings.TrimRight(u.EscapedPath(), "/")}
}

// Connection reads the endpoint, TLS policy and secret without requiring DNS settings.
func Connection(raw map[string]any) Settings {
	return Settings{
		URL:           strings.TrimRight(strings.TrimSpace(str(raw[KeyURL])), "/"),
		Token:         strings.TrimSpace(str(raw[KeyToken])),
		TLSSkipVerify: boolean(raw[KeyTLSSkipVerify]),
	}
}

// ParseIPv4 validates an IPv4 address and returns its canonical form.
func ParseIPv4(v string) (string, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(v))
	if err != nil || !addr.Unmap().Is4() {
		return "", fmt.Errorf("%q is not a valid IPv4 address", v)
	}
	return addr.Unmap().String(), nil
}

// ParseIPv6 validates an IPv6 address and returns its canonical form.
func ParseIPv6(v string) (string, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(v))
	if err != nil || !addr.Is6() || addr.Is4In6() || addr.Zone() != "" {
		return "", fmt.Errorf("%q is not a valid IPv6 address", v)
	}
	return addr.String(), nil
}

// ValidateOwnerID checks that the owner id fits into the ownership tag.
func ValidateOwnerID(v string) error {
	if len(v) > MaxOwnerIDLen {
		return fmt.Errorf("the owner id may have at most %d characters", MaxOwnerIDLen)
	}
	if strings.ContainsAny(v, ";= \t\r\n{}") {
		return fmt.Errorf("the owner id %q may not contain spaces, ';', '=' or braces", v)
	}
	return nil
}

var zoneProfile = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(false))

// NormalizeZones lower-cases, converts IDNs to ASCII, removes trailing dots
// and duplicates, and reports invalid entries.
func NormalizeZones(in []string) ([]string, []error) {
	var out []string
	var errs []error
	for _, z := range in {
		z = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(z)), ".")
		if z == "" {
			continue
		}
		ascii, err := zoneProfile.ToASCII(z)
		if err != nil || ascii == "" || strings.Contains(ascii, "..") || strings.ContainsAny(ascii, "*/ ") {
			errs = append(errs, fmt.Errorf("%q is not a valid zone name", z))
			continue
		}
		if !slices.Contains(out, ascii) {
			out = append(out, ascii)
		}
	}
	slices.Sort(out)
	return out, errs
}

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return fmt.Sprint(t)
	}
}

func boolean(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		b, _ := strconv.ParseBool(strings.TrimSpace(t))
		return b
	default:
		return false
	}
}

func number(v any) (int, error) {
	switch t := v.(type) {
	case float64:
		if t != math.Trunc(t) {
			return 0, fmt.Errorf("%v is not a whole number", t)
		}
		return int(t), nil
	case int:
		return t, nil
	case int64:
		return int(t), nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0, fmt.Errorf("%q is not a number", t)
		}
		return n, nil
	default:
		return 0, fmt.Errorf("%v is not a number", v)
	}
}

func list(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		// Tolerate a comma or newline separated string.
		return strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' })
	default:
		return nil
	}
}
