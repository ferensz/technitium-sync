package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ferensz/technitium-sync/internal/reconcile"
	"github.com/ferensz/technitium-sync/internal/technitium"
)

type fakeSyncer struct {
	last     *reconcile.Result
	runs     []reconcile.RunOptions
	ignored  []reconcile.Key
	takeover []reconcile.Key
	checkErr error
	checked  []string
}

func (f *fakeSyncer) Last() *reconcile.Result { return f.last }
func (f *fakeSyncer) Run(_ context.Context, o reconcile.RunOptions) (*reconcile.Result, error) {
	f.runs = append(f.runs, o)
	return &reconcile.Result{Trigger: o.Trigger, Preview: o.Preview}, nil
}
func (f *fakeSyncer) SetIgnored(_ context.Context, k reconcile.Key, on bool) error {
	if on {
		f.ignored = append(f.ignored, k)
	} else {
		f.ignored = nil
	}
	return nil
}
func (f *fakeSyncer) Ignored(context.Context) ([]reconcile.Key, error) { return f.ignored, nil }
func (f *fakeSyncer) SetTakeover(_ context.Context, k reconcile.Key, on bool) error {
	if on {
		f.takeover = append(f.takeover, k)
	} else {
		f.takeover = slices.DeleteFunc(f.takeover, func(x reconcile.Key) bool { return x == k })
	}
	return nil
}
func (f *fakeSyncer) CheckConnection(_ context.Context, url, token string, _ bool) (technitium.Session, []technitium.Zone, error) {
	f.checked = append(f.checked, url+"|"+token)
	if f.checkErr != nil {
		return technitium.Session{}, nil, f.checkErr
	}
	return technitium.Session{Username: "sync", Version: "15.6.2"}, []technitium.Zone{
		{Name: "z.example.com", Type: "Primary"},
		{Name: "localhost", Type: "Primary", Internal: true},
		{Name: "a.example.com", Type: "Secondary"},
	}, nil
}

type infoLog struct{ lines []string }

func (l *infoLog) Infof(format string, _ ...any) { l.lines = append(l.lines, format) }

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Nginx-UI-User", "admin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func newAPI(f *fakeSyncer) (http.Handler, *infoLog) {
	l := &infoLog{}
	return New(f, func(r *http.Request) string { return r.Header.Get("Nginx-UI-User") }, l).Handler(), l
}

func TestStatusPreviewsWhenNothingRan(t *testing.T) {
	f := &fakeSyncer{}
	h, _ := newAPI(f)
	rec := do(t, h, "GET", "/status", "")
	if rec.Code != 200 {
		t.Fatalf("code %d: %s", rec.Code, rec.Body)
	}
	if len(f.runs) != 1 || !f.runs[0].Preview {
		t.Fatalf("runs = %+v, want one preview", f.runs)
	}
	var resp StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Result == nil || resp.Ignored == nil {
		t.Errorf("resp = %+v", resp)
	}

	f.last = &reconcile.Result{Trigger: "cron"}
	do(t, h, "GET", "/status", "")
	if len(f.runs) != 1 {
		t.Errorf("status ran again although a result exists")
	}
}

func TestSyncAndPreview(t *testing.T) {
	f := &fakeSyncer{}
	h, log := newAPI(f)
	do(t, h, "POST", "/sync", "")
	do(t, h, "POST", "/preview", "")
	if len(f.runs) != 2 || f.runs[0].Preview || !f.runs[1].Preview {
		t.Fatalf("runs = %+v", f.runs)
	}
	if len(log.lines) != 1 {
		t.Errorf("sync not audited: %v", log.lines)
	}
}

func TestIgnoreAndTakeover(t *testing.T) {
	f := &fakeSyncer{}
	h, _ := newAPI(f)

	if rec := do(t, h, "POST", "/records/ignore", `{"name":"WWW.example.com.","type":"a"}`); rec.Code != 200 {
		t.Fatalf("ignore: %d %s", rec.Code, rec.Body)
	}
	if len(f.ignored) != 1 || f.ignored[0] != (reconcile.Key{Name: "www.example.com", Type: "A"}) {
		t.Fatalf("ignored = %+v", f.ignored)
	}
	if rec := do(t, h, "DELETE", "/records/ignore?name=www.example.com&type=A", ""); rec.Code != 200 {
		t.Fatalf("unignore: %d", rec.Code)
	}
	if len(f.ignored) != 0 {
		t.Fatalf("still ignored: %+v", f.ignored)
	}

	if rec := do(t, h, "POST", "/records/takeover", `{"name":"api.example.com","type":"AAAA"}`); rec.Code != 200 {
		t.Fatalf("takeover: %d", rec.Code)
	}
	if len(f.takeover) != 1 || f.takeover[0] != (reconcile.Key{Name: "api.example.com", Type: "AAAA"}) {
		t.Fatalf("saved takeovers = %+v", f.takeover)
	}
	if last := f.runs[len(f.runs)-1]; last.Trigger != "take over api.example.com/AAAA" {
		t.Fatalf("takeover run = %+v", last)
	}
	if rec := do(t, h, "DELETE", "/records/takeover?name=api.example.com&type=AAAA", ""); rec.Code != 200 {
		t.Fatalf("cancel takeover: %d", rec.Code)
	}
	if len(f.takeover) != 0 {
		t.Fatalf("takeover not cancelled: %+v", f.takeover)
	}
	if rec := do(t, h, "DELETE", "/records/takeover?type=A", ""); rec.Code != 400 {
		t.Errorf("cancel without name: code %d, want 400", rec.Code)
	}

	for _, body := range []string{`{"name":"","type":"A"}`, `{"name":"x.example.com","type":"CNAME"}`, `{bad`} {
		if rec := do(t, h, "POST", "/records/takeover", body); rec.Code != 400 {
			t.Errorf("body %s: code %d, want 400", body, rec.Code)
		}
	}
}

func TestCheck(t *testing.T) {
	f := &fakeSyncer{}
	h, _ := newAPI(f)
	rec := do(t, h, "POST", "/technitium/check", `{"url":"http://dns:5380","token":"__NGINX_UI_REDACTED__"}`)
	var resp CheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Version != "15.6.2" || len(resp.Zones) != 2 {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Zones[0].Name != "a.example.com" || resp.Zones[0].Writable || !resp.Zones[1].Writable {
		t.Errorf("zones = %+v", resp.Zones)
	}
	if f.checked[0] != "http://dns:5380|__NGINX_UI_REDACTED__" {
		t.Errorf("placeholder not passed through to the syncer: %v", f.checked)
	}

	f.checkErr = technitium.ErrInvalidToken
	rec = do(t, h, "POST", "/technitium/check", `{"url":"http://dns:5380","token":"bad"}`)
	resp = CheckResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.OK || !strings.Contains(resp.Error, "rejected") {
		t.Errorf("invalid token resp = %+v", resp)
	}

	f.checkErr = errors.New("dial tcp: refused")
	rec = do(t, h, "POST", "/technitium/check", `{"url":"http://dns:5380","token":"x"}`)
	resp = CheckResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.OK || resp.Error == "" || resp.Zones == nil {
		t.Errorf("error resp = %+v", resp)
	}
}

func TestUnknownRoute(t *testing.T) {
	h, _ := newAPI(&fakeSyncer{})
	if rec := do(t, h, "GET", "/nope", ""); rec.Code != 404 {
		t.Errorf("code = %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/sync", ""); rec.Code != 405 {
		t.Errorf("GET /sync code = %d, want 405", rec.Code)
	}
}
