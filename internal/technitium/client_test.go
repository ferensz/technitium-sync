package technitium

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type recorded struct {
	path   string
	auth   string
	params url.Values
}

func newServer(t *testing.T, handler func(path string, params url.Values) string) (*Client, *[]recorded) {
	t.Helper()
	var calls []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, recorded{path: r.URL.Path, auth: r.Header.Get("Authorization"), params: r.PostForm})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(handler(r.URL.Path, r.PostForm)))
	}))
	t.Cleanup(srv.Close)

	c, err := New(Options{BaseURL: srv.URL + "/", Token: "tok123"})
	if err != nil {
		t.Fatal(err)
	}
	return c, &calls
}

func TestNewValidation(t *testing.T) {
	cases := map[string]Options{
		"empty url":  {Token: "x"},
		"bad scheme": {BaseURL: "ftp://dns", Token: "x"},
		"no host":    {BaseURL: "http://", Token: "x"},
		"no token":   {BaseURL: "http://dns:5380"},
	}
	for name, opts := range cases {
		if _, err := New(opts); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if _, err := New(Options{BaseURL: "https://dns.lan:5380/sub/", Token: "x"}); err != nil {
		t.Errorf("valid options: %v", err)
	}
}

func TestTokenSentBothWays(t *testing.T) {
	c, calls := newServer(t, func(string, url.Values) string {
		return `{"status":"ok","response":{"zones":[]}}`
	})
	if _, err := c.ListZones(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	if got.path != "/api/zones/list" {
		t.Errorf("path = %q", got.path)
	}
	if got.auth != "Bearer tok123" {
		t.Errorf("auth header = %q", got.auth)
	}
	if got.params.Get("token") != "tok123" {
		t.Errorf("token param = %q", got.params.Get("token"))
	}
}

func TestClientRefusesRedirect(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached the redirect destination")
		http.NotFound(w, r)
	}))
	defer destination.Close()

	for _, tt := range []struct {
		name         string
		status       int
		location     string
		wantTarget   string
		customClient bool
	}{
		{"307 relative", http.StatusTemporaryRedirect, "/redirected", "/redirected", true},
		{"308 absolute", http.StatusPermanentRedirect, destination.URL + "/redirected?omit=private#fragment", destination.URL + "/redirected", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/zones/list" {
					t.Errorf("request followed redirect to %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Location", tt.location)
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()
			opts := Options{BaseURL: srv.URL, Token: "test-token"}
			if tt.customClient {
				opts.HTTPClient = srv.Client()
			}
			c, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			wantTarget := srv.URL + tt.wantTarget
			if !strings.HasPrefix(tt.wantTarget, "/") {
				wantTarget = tt.wantTarget
			}
			_, err = c.ListZones(context.Background())
			if err == nil || !strings.Contains(err.Error(), `redirect to "`+wantTarget+`" refused`) {
				t.Fatalf("redirect error = %v, want refusal naming %q", err, wantTarget)
			}
		})
	}
}

func TestErrorEnvelopes(t *testing.T) {
	c, _ := newServer(t, func(path string, _ url.Values) string {
		if strings.Contains(path, "list") {
			return `{"status":"invalid-token","errorMessage":"Invalid token or session expired."}`
		}
		return `{"status":"error","errorMessage":"Cannot add record: record already exists.","innerErrorMessage":"inner"}`
	})

	_, err := c.ListZones(context.Background())
	if !errors.Is(err, ErrInvalidToken) {
		t.Errorf("ListZones err = %v, want ErrInvalidToken", err)
	}

	err = c.Add(context.Background(), AddRecord{Zone: "example.com", Domain: "a.example.com", Type: "A", Value: "1.2.3.4"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Add err = %v, want *APIError", err)
	}
	if !strings.Contains(apiErr.Error(), "already exists") || !strings.Contains(apiErr.Error(), "inner") {
		t.Errorf("message = %q", apiErr.Error())
	}
}

func TestNonJSONResponse(t *testing.T) {
	c, _ := newServer(t, func(string, url.Values) string { return "<html>login</html>" })
	if _, err := c.ListZones(context.Background()); err == nil || !strings.Contains(err.Error(), "unexpected response") {
		t.Errorf("err = %v", err)
	}
}

func TestListZones(t *testing.T) {
	c, _ := newServer(t, func(string, url.Values) string {
		return `{"status":"ok","response":{"zones":[
			{"name":"Example.COM","type":"Primary","internal":false,"disabled":false},
			{"name":"sec.example.org","type":"Secondary","internal":false,"disabled":false},
			{"name":"localhost","type":"Primary","internal":true,"disabled":false},
			{"name":"fwd.lan","type":"Forwarder","internal":false,"disabled":true}]}}`
	})
	zones, err := c.ListZones(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"example.com": true, "sec.example.org": false, "localhost": false, "fwd.lan": true}
	if len(zones) != len(want) {
		t.Fatalf("got %d zones", len(zones))
	}
	for _, z := range zones {
		w, ok := want[z.Name]
		if !ok {
			t.Errorf("unexpected zone name %q", z.Name)
			continue
		}
		if z.Writable() != w {
			t.Errorf("%s writable = %v, want %v", z.Name, z.Writable(), w)
		}
	}
}

func TestListZoneRecords(t *testing.T) {
	c, calls := newServer(t, func(_ string, p url.Values) string {
		if p.Get("zone") == "missing.example.com" {
			return `{"status":"ok","response":{"zone":{"name":"example.com"},"records":[]}}`
		}
		return `{"status":"ok","response":{"zone":{"name":"example.com","type":"Primary"},"records":[
			{"name":"WWW.example.com","type":"A","ttl":300,"disabled":false,"comments":"managed","rData":{"ipAddress":"10.0.0.1"}},
			{"name":"v6.example.com","type":"AAAA","ttl":300,"rData":{"ipAddress":"2001:0db8:0000:0000:0000:0000:0000:0001"}},
			{"name":"alias.example.com","type":"CNAME","ttl":300,"rData":{"cname":"Target.Example.com."}},
			{"name":"example.com","type":"SOA","ttl":900,"rData":{}}]}}`
	})

	recs, err := c.ListZoneRecords(context.Background(), "Example.com.")
	if err != nil {
		t.Fatal(err)
	}
	p := (*calls)[0].params
	if p.Get("domain") != "example.com" || p.Get("zone") != "example.com" || p.Get("listZone") != "true" {
		t.Errorf("params = %v", p)
	}
	if len(recs) != 4 {
		t.Fatalf("got %d records", len(recs))
	}
	if recs[0].Name != "www.example.com" || recs[0].Value() != "10.0.0.1" || recs[0].Comments != "managed" {
		t.Errorf("rec0 = %+v", recs[0])
	}
	if recs[1].Value() != "2001:db8::1" {
		t.Errorf("AAAA value = %q", recs[1].Value())
	}
	if recs[2].Value() != "target.example.com" {
		t.Errorf("CNAME value = %q", recs[2].Value())
	}

	if _, err := c.ListZoneRecords(context.Background(), "missing.example.com"); !errors.Is(err, ErrZoneMismatch) {
		t.Errorf("fallback zone err = %v, want ErrZoneMismatch", err)
	}
}

func TestAddUpdateDeleteParams(t *testing.T) {
	c, calls := newServer(t, func(string, url.Values) string { return `{"status":"ok","response":{}}` })
	ctx := context.Background()

	if err := c.Add(ctx, AddRecord{Zone: "example.com", Domain: "*.Example.com", Type: "A", Value: "10.0.0.1", TTL: 300, Comments: "tag", Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(ctx, UpdateRecord{Zone: "example.com", Domain: "www.example.com", Type: "A", OldValue: "10.0.0.1", NewValue: "10.0.0.2", TTL: 600, Comments: "tag2"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, DeleteRecord{Zone: "example.com", Domain: "www.example.com", Type: "AAAA", Value: "2001:db8::1"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, DeleteRecord{Zone: "example.com", Domain: "alias.example.com", Type: "CNAME", Value: "ignored"}); err != nil {
		t.Fatal(err)
	}

	add := (*calls)[0]
	if add.path != "/api/zones/records/add" || add.params.Get("domain") != "*.example.com" || add.params.Get("overwrite") != "true" ||
		add.params.Get("ttl") != "300" || add.params.Get("comments") != "tag" || add.params.Get("ipAddress") != "10.0.0.1" {
		t.Errorf("add = %+v", add)
	}

	upd := (*calls)[1]
	for k, want := range map[string]string{"ipAddress": "10.0.0.1", "newIpAddress": "10.0.0.2", "ttl": "600", "comments": "tag2", "disable": "false"} {
		if got := upd.params.Get(k); got != want {
			t.Errorf("update %s = %q, want %q", k, got, want)
		}
	}

	del := (*calls)[2]
	if del.path != "/api/zones/records/delete" || del.params.Get("ipAddress") != "2001:db8::1" || del.params.Get("type") != "AAAA" {
		t.Errorf("delete = %+v", del)
	}
	if _, ok := (*calls)[3].params["ipAddress"]; ok {
		t.Errorf("CNAME delete must not send ipAddress")
	}
}

func TestCheckSession(t *testing.T) {
	c, _ := newServer(t, func(string, url.Values) string {
		return `{"status":"ok","displayName":"Sync Bot","username":"sync","info":{"version":"15.6.2"}}`
	})
	s, err := c.CheckSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Username != "sync" || s.DisplayName != "Sync Bot" || s.Version != "15.6.2" {
		t.Errorf("session = %+v", s)
	}
}

func TestHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	c, _ := New(Options{BaseURL: srv.URL, Token: "x"})
	if _, err := c.ListZones(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("err = %v", err)
	}
}
