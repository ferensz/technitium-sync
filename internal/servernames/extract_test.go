package servernames

import (
	"reflect"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		in     string
		want   []string
		reason bool
	}{
		{"www.Example.com", []string{"www.example.com"}, false},
		{"www.example.com.", []string{"www.example.com"}, false},
		{`"quoted.example.com"`, []string{"quoted.example.com"}, false},
		{`'single.example.com'`, []string{"single.example.com"}, false},
		{"*.example.com", []string{"*.example.com"}, false},
		{".example.com", []string{"example.com", "*.example.com"}, false},
		{"bücher.example.com", []string{"xn--bcher-kva.example.com"}, false},
		{"_", nil, true},
		{`""`, nil, true},
		{"localhost", nil, true},
		{"app.localhost", nil, true},
		{"example.*", nil, true},
		{"www.*.example.com", nil, true},
		{`~^(?<sub>.+)\.example\.com$`, nil, true},
		{"$hostname", nil, true},
		{"192.168.1.10", nil, true},
		{"[2001:db8::1]", nil, true},
		{"intranet", nil, true},
	}
	for _, c := range cases {
		got, reason := Normalize(c.in)
		if (reason != "") != c.reason {
			t.Errorf("Normalize(%q) reason = %q, want skipped=%v", c.in, reason, c.reason)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("Normalize(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestExtract(t *testing.T) {
	src := `
# server_name commented.example.com;
upstream backend { server 127.0.0.1:8080; }

server {
    listen 80;
    listen [::]:80;
    server_name www.example.com "api.example.com" .wild.example.org _; # trailing comment
    my_custom_directive on;

    location / {
        proxy_pass http://backend;
        content_by_lua_block {
            ngx.say("server_name lua.example.com;")
        }
    }
}

server {
    listen 443 ssl;
    server_name www.example.com ~^(?<sub>.+)\.example\.net$ example.*;
    ssl_certificate /etc/ssl/x.pem;
}
`
	res, err := Extract(src)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"*.wild.example.org", "api.example.com", "wild.example.org", "www.example.com"}
	if !reflect.DeepEqual(res.Names, want) {
		t.Errorf("names = %v, want %v", res.Names, want)
	}
	if len(res.Skipped) != 3 {
		t.Errorf("skipped = %+v, want 3 entries (_, regex, example.*)", res.Skipped)
	}
}

func TestExtractNoServer(t *testing.T) {
	res, err := Extract("map $host $x { default 0; }\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Names) != 0 {
		t.Errorf("names = %v", res.Names)
	}
}

func TestExtractBroken(t *testing.T) {
	if _, err := Extract("server { server_name a.example.com;\n"); err == nil {
		t.Error("expected parse error for unbalanced braces")
	}
}
