// Package technitium is a small client for the parts of the Technitium DNS
// Server HTTP API this plugin needs: session checks, zone listing and A, AAAA
// and CNAME record management.
//
// Every call is a form encoded POST. Technitium answers errors with HTTP 200
// and a status field in the JSON envelope, so the envelope is always checked.
// The token travels both as a Bearer header (v15+) and as the token form
// field (older servers).
package technitium

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultTimeout bounds one API request.
const DefaultTimeout = 15 * time.Second

// ErrInvalidToken is returned when Technitium rejects the token or the
// session expired.
var ErrInvalidToken = errors.New("technitium: invalid token or session expired")

// APIError is an error envelope returned by Technitium.
type APIError struct {
	Endpoint string
	Status   string
	Message  string
	Inner    string
}

func (e *APIError) Error() string {
	msg := e.Message
	if e.Inner != "" {
		msg += ": " + e.Inner
	}
	return fmt.Sprintf("technitium %s: %s", e.Endpoint, msg)
}

// Options configures a Client.
type Options struct {
	BaseURL            string
	Token              string
	InsecureSkipVerify bool
	Timeout            time.Duration
	// HTTPClient overrides the client built from the other options (tests).
	HTTPClient *http.Client
}

// Client talks to one Technitium DNS Server.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New validates the options and builds a client.
func New(opts Options) (*Client, error) {
	raw := strings.TrimSpace(opts.BaseURL)
	if raw == "" {
		return nil, errors.New("technitium: server URL is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("technitium: invalid server URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("technitium: server URL must start with http:// or https://")
	}
	if u.Hostname() == "" || u.User != nil {
		return nil, errors.New("technitium: server URL must have a host and must not contain credentials")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery, u.Fragment = "", ""

	if strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("technitium: API token is empty")
	}

	hc := opts.HTTPClient
	if hc == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		if opts.InsecureSkipVerify {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // opt-in setting for self-signed servers
		}
		hc = &http.Client{Timeout: timeout, Transport: tr}
	}

	client := *hc
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: u, token: strings.TrimSpace(opts.Token), http: &client}, nil
}

// envelope is the common shape of every Technitium answer.
type envelope struct {
	Status            string          `json:"status"`
	ErrorMessage      string          `json:"errorMessage"`
	InnerErrorMessage string          `json:"innerErrorMessage"`
	Response          json.RawMessage `json:"response"`
}

// call POSTs params to endpoint and returns the raw body after the envelope
// was checked.
func (c *Client) call(ctx context.Context, endpoint string, params url.Values) ([]byte, *envelope, error) {
	if params == nil {
		params = url.Values{}
	}
	params.Set("token", c.token)

	u := *c.base
	u.Path = c.base.Path + endpoint

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(params.Encode()))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("technitium %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		target, err := resp.Location()
		if err != nil {
			return nil, nil, fmt.Errorf("technitium %s: HTTP %d: redirect refused (no usable Location header)", endpoint, resp.StatusCode)
		}
		target.User = nil
		target.RawQuery, target.Fragment, target.RawFragment = "", "", ""
		target.ForceQuery = false
		return nil, nil, fmt.Errorf("technitium %s: HTTP %d: redirect to %q refused", endpoint, resp.StatusCode, target.String())
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("technitium %s: read response: %w", endpoint, err)
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "…"
		}
		if snippet == "" {
			snippet = http.StatusText(resp.StatusCode)
		}
		return nil, nil, fmt.Errorf("technitium %s: HTTP %d: %s", endpoint, resp.StatusCode, snippet)
	}

	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, nil, fmt.Errorf("technitium %s: unexpected response (is the URL pointing at the Technitium web console?): %w", endpoint, err)
	}
	switch env.Status {
	case "ok":
		return body, &env, nil
	case "invalid-token":
		return nil, nil, ErrInvalidToken
	case "":
		return nil, nil, fmt.Errorf("technitium %s: response has no status", endpoint)
	default:
		msg := env.ErrorMessage
		if msg == "" {
			msg = env.Status
		}
		return nil, nil, &APIError{Endpoint: endpoint, Status: env.Status, Message: msg, Inner: env.InnerErrorMessage}
	}
}

// Session describes the user behind the token.
type Session struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Version     string `json:"version"`
}

// CheckSession validates the token and returns the user it belongs to.
func (c *Client) CheckSession(ctx context.Context) (Session, error) {
	body, env, err := c.call(ctx, "/api/user/session/get", nil)
	if err != nil {
		return Session{}, err
	}

	type info struct {
		Version string `json:"version"`
	}
	var top struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Info        *info  `json:"info"`
	}
	// Older and newer servers differ on whether the payload is wrapped.
	src := body
	if len(env.Response) > 0 && string(env.Response) != "null" {
		src = env.Response
	}
	if err := json.Unmarshal(src, &top); err != nil {
		return Session{}, fmt.Errorf("technitium session/get: %w", err)
	}
	s := Session{Username: top.Username, DisplayName: top.DisplayName}
	if top.Info != nil {
		s.Version = top.Info.Version
	}
	return s, nil
}

// Zone is one entry of the zone list.
type Zone struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Internal bool   `json:"internal"`
	Disabled bool   `json:"disabled"`
}

// Writable reports whether records can be added to the zone.
func (z Zone) Writable() bool {
	return !z.Internal && (z.Type == "Primary" || z.Type == "Forwarder")
}

// ListZones returns every zone the token may see.
func (c *Client) ListZones(ctx context.Context) ([]Zone, error) {
	_, env, err := c.call(ctx, "/api/zones/list", nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Zones []Zone `json:"zones"`
	}
	if err := json.Unmarshal(env.Response, &resp); err != nil {
		return nil, fmt.Errorf("technitium zones/list: %w", err)
	}
	for i := range resp.Zones {
		resp.Zones[i].Name = NormalizeName(resp.Zones[i].Name)
	}
	return resp.Zones, nil
}

// RData is the record data of the types this client handles.
type RData struct {
	IPAddress string `json:"ipAddress,omitempty"`
	CNAME     string `json:"cname,omitempty"`
}

// Record is one resource record.
type Record struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	TTL       int    `json:"ttl"`
	ExpiryTTL int    `json:"expiryTtl,omitempty"`
	Disabled  bool   `json:"disabled"`
	Comments  string `json:"comments,omitempty"`
	RData     RData  `json:"rData"`
}

// Value returns the comparable record value: a canonical IP address for A
// and AAAA, the target name for CNAME.
func (r Record) Value() string {
	switch r.Type {
	case "A", "AAAA":
		return CanonicalIP(r.RData.IPAddress)
	case "CNAME":
		return NormalizeName(r.RData.CNAME)
	default:
		return ""
	}
}

// ErrZoneMismatch means Technitium answered for another zone than the one
// asked for, which it does when the zone does not exist and a parent does.
var ErrZoneMismatch = errors.New("technitium: zone not found")

// ListZoneRecords returns every record of a zone.
func (c *Client) ListZoneRecords(ctx context.Context, zone string) ([]Record, error) {
	zone = NormalizeName(zone)
	params := url.Values{}
	params.Set("domain", zone)
	params.Set("zone", zone)
	params.Set("listZone", "true")

	_, env, err := c.call(ctx, "/api/zones/records/get", params)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Zone struct {
			Name string `json:"name"`
		} `json:"zone"`
		Records []Record `json:"records"`
	}
	if err := json.Unmarshal(env.Response, &resp); err != nil {
		return nil, fmt.Errorf("technitium zones/records/get: %w", err)
	}
	if got := NormalizeName(resp.Zone.Name); got != zone {
		return nil, fmt.Errorf("%w: asked for %q, server answered for %q", ErrZoneMismatch, zone, got)
	}
	for i := range resp.Records {
		resp.Records[i].Name = NormalizeName(resp.Records[i].Name)
	}
	return resp.Records, nil
}

// AddRecord describes a record to create.
type AddRecord struct {
	Zone      string
	Domain    string
	Type      string // A, AAAA or CNAME
	Value     string // IP address or CNAME target
	TTL       int
	Comments  string
	Overwrite bool
}

// Add creates a record.
func (c *Client) Add(ctx context.Context, r AddRecord) error {
	params := url.Values{}
	params.Set("zone", NormalizeName(r.Zone))
	params.Set("domain", NormalizeName(r.Domain))
	params.Set("type", r.Type)
	if r.Type == "CNAME" {
		params.Set("cname", r.Value)
	} else {
		params.Set("ipAddress", r.Value)
	}
	if r.TTL > 0 || r.Type == "CNAME" {
		params.Set("ttl", strconv.Itoa(r.TTL))
	}
	if r.Comments != "" {
		params.Set("comments", r.Comments)
	}
	if r.Overwrite {
		params.Set("overwrite", "true")
	}
	_, _, err := c.call(ctx, "/api/zones/records/add", params)
	return err
}

// UpdateRecord describes a change to an existing A or AAAA record.
type UpdateRecord struct {
	Zone     string
	Domain   string
	Type     string
	OldValue string
	NewValue string
	TTL      int
	Comments string
}

// Update changes an existing record. Technitium resets every field the
// request leaves out, so ttl, comments and disable are always sent.
func (c *Client) Update(ctx context.Context, r UpdateRecord) error {
	params := url.Values{}
	params.Set("zone", NormalizeName(r.Zone))
	params.Set("domain", NormalizeName(r.Domain))
	params.Set("type", r.Type)
	params.Set("ipAddress", r.OldValue)
	params.Set("newIpAddress", r.NewValue)
	params.Set("ttl", strconv.Itoa(r.TTL))
	params.Set("comments", r.Comments)
	params.Set("disable", "false")
	_, _, err := c.call(ctx, "/api/zones/records/update", params)
	return err
}

// DeleteRecord identifies a record to remove. Value is required for A and
// AAAA and ignored for CNAME.
type DeleteRecord struct {
	Zone   string
	Domain string
	Type   string
	Value  string
}

// Delete removes a record.
func (c *Client) Delete(ctx context.Context, r DeleteRecord) error {
	params := url.Values{}
	params.Set("zone", NormalizeName(r.Zone))
	params.Set("domain", NormalizeName(r.Domain))
	params.Set("type", r.Type)
	if r.Type == "A" || r.Type == "AAAA" {
		params.Set("ipAddress", r.Value)
	}
	_, _, err := c.call(ctx, "/api/zones/records/delete", params)
	return err
}

// NormalizeName lower-cases a domain name and drops the trailing dot.
func NormalizeName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// CanonicalIP returns the canonical text form of an IP address, or the input
// unchanged when it does not parse.
func CanonicalIP(s string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return strings.TrimSpace(s)
	}
	return addr.Unmap().String()
}
