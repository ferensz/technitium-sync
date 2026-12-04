// Package httpapi serves the plugin's http capability: the JSON API the
// browser bundle calls through /api/plugins/<id>/http/*.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ferensz/technitium-sync/internal/reconcile"
	"github.com/ferensz/technitium-sync/internal/technitium"
)

// Syncer is the part of reconcile.Syncer the API needs.
type Syncer interface {
	Last() *reconcile.Result
	Run(ctx context.Context, opts reconcile.RunOptions) (*reconcile.Result, error)
	SetIgnored(ctx context.Context, key reconcile.Key, ignore bool) error
	Ignored(ctx context.Context) ([]reconcile.Key, error)
	SetTakeover(ctx context.Context, key reconcile.Key, on bool) error
	CheckConnection(ctx context.Context, url, token string, skipVerify bool) (technitium.Session, []technitium.Zone, error)
}

// UserFunc returns the nginx-ui user behind a request, for the log.
type UserFunc func(r *http.Request) string

// Logger receives audit lines.
type Logger interface {
	Infof(format string, args ...any)
}

// API serves the plugin endpoints.
type API struct {
	syncer Syncer
	user   UserFunc
	log    Logger
}

// New builds the API.
func New(s Syncer, user UserFunc, log Logger) *API {
	return &API{syncer: s, user: user, log: log}
}

// runTimeout bounds a run started from the browser.
const runTimeout = 2 * time.Minute

// Handler returns the routes.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", a.status)
	mux.HandleFunc("POST /sync", a.sync)
	mux.HandleFunc("POST /preview", a.preview)
	mux.HandleFunc("GET /records/ignore", a.listIgnored)
	mux.HandleFunc("POST /records/ignore", a.ignore(true))
	mux.HandleFunc("DELETE /records/ignore", a.ignore(false))
	mux.HandleFunc("POST /records/takeover", a.takeover(true))
	mux.HandleFunc("DELETE /records/takeover", a.takeover(false))
	mux.HandleFunc("POST /technitium/check", a.check)
	return mux
}

// StatusResponse is the body of GET /status and of the run endpoints.
type StatusResponse struct {
	Result  *reconcile.Result `json:"result"`
	Ignored []reconcile.Key   `json:"ignored"`
}

func (a *API) respond(w http.ResponseWriter, r *http.Request, res *reconcile.Result) {
	ignored, err := a.syncer.Ignored(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if ignored == nil {
		ignored = []reconcile.Key{}
	}
	writeJSON(w, http.StatusOK, StatusResponse{Result: res, Ignored: ignored})
}

func (a *API) status(w http.ResponseWriter, r *http.Request) {
	res := a.syncer.Last()
	if res == nil {
		ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
		defer cancel()
		res, _ = a.syncer.Run(ctx, reconcile.RunOptions{Trigger: "status", Preview: true})
	}
	a.respond(w, r, res)
}

func (a *API) sync(w http.ResponseWriter, r *http.Request) {
	a.audit(r, "sync now")
	ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
	defer cancel()
	res, _ := a.syncer.Run(ctx, reconcile.RunOptions{Trigger: "manual"})
	a.respond(w, r, res)
}

func (a *API) preview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
	defer cancel()
	res, _ := a.syncer.Run(ctx, reconcile.RunOptions{Trigger: "preview", Preview: true})
	a.respond(w, r, res)
}

func (a *API) listIgnored(w http.ResponseWriter, r *http.Request) {
	keys, err := a.syncer.Ignored(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if keys == nil {
		keys = []reconcile.Key{}
	}
	writeJSON(w, http.StatusOK, keys)
}

func (a *API) ignore(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := readKey(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if on {
			a.audit(r, "ignore "+key.String())
		} else {
			a.audit(r, "stop ignoring "+key.String())
		}
		if err := a.syncer.SetIgnored(r.Context(), key, on); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
		defer cancel()
		res, _ := a.syncer.Run(ctx, reconcile.RunOptions{Trigger: "ignore list changed"})
		a.respond(w, r, res)
	}
}

// takeover saves (on) or cancels a takeover request, then runs. A saved
// request stays until the record is ours, so it survives dry-run.
func (a *API) takeover(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, err := readKey(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		trigger := "take over " + key.String()
		if !on {
			trigger = "cancel take over " + key.String()
		}
		a.audit(r, trigger)
		if err := a.syncer.SetTakeover(r.Context(), key, on); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
		defer cancel()
		res, _ := a.syncer.Run(ctx, reconcile.RunOptions{Trigger: trigger})
		a.respond(w, r, res)
	}
}

// CheckRequest is the body of POST /technitium/check.
type CheckRequest struct {
	URL           string `json:"url"`
	Token         string `json:"token"`
	TLSSkipVerify bool   `json:"tls_skip_verify"`
}

// CheckZone is one zone of a CheckResponse.
type CheckZone struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Writable bool   `json:"writable"`
	Disabled bool   `json:"disabled"`
}

// CheckResponse is the body of POST /technitium/check.
type CheckResponse struct {
	OK          bool        `json:"ok"`
	Error       string      `json:"error,omitempty"`
	Username    string      `json:"username,omitempty"`
	DisplayName string      `json:"display_name,omitempty"`
	Version     string      `json:"version,omitempty"`
	Zones       []CheckZone `json:"zones"`
}

func (a *API) check(w http.ResponseWriter, r *http.Request) {
	var req CheckRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid JSON body"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	sess, zones, err := a.syncer.CheckConnection(ctx, req.URL, req.Token, req.TLSSkipVerify)
	resp := CheckResponse{Zones: []CheckZone{}}
	if err != nil {
		resp.Error = err.Error()
		if errors.Is(err, technitium.ErrInvalidToken) {
			resp.Error = "Technitium rejected the API token"
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp.OK = true
	resp.Username, resp.DisplayName, resp.Version = sess.Username, sess.DisplayName, sess.Version
	for _, z := range zones {
		if z.Internal || z.Name == "" {
			continue
		}
		resp.Zones = append(resp.Zones, CheckZone{Name: z.Name, Type: z.Type, Writable: z.Writable(), Disabled: z.Disabled})
	}
	slices.SortFunc(resp.Zones, func(x, y CheckZone) int { return strings.Compare(x.Name, y.Name) })
	writeJSON(w, http.StatusOK, resp)
}

func readKey(r *http.Request) (reconcile.Key, error) {
	var k reconcile.Key
	if r.ContentLength != 0 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<10)).Decode(&k); err != nil {
			return k, errors.New("invalid JSON body")
		}
	}
	if k.Name == "" {
		k.Name = r.URL.Query().Get("name")
	}
	if k.Type == "" {
		k.Type = r.URL.Query().Get("type")
	}
	k.Name = technitium.NormalizeName(k.Name)
	k.Type = strings.ToUpper(strings.TrimSpace(k.Type))
	if k.Name == "" {
		return k, errors.New("name is required")
	}
	if k.Type != "A" && k.Type != "AAAA" {
		return k, errors.New("type must be A or AAAA")
	}
	return k, nil
}

func (a *API) audit(r *http.Request, action string) {
	if a.log == nil {
		return
	}
	user := "unknown user"
	if a.user != nil {
		if u := a.user(r); u != "" {
			user = u
		}
	}
	a.log.Infof("%s: %s", user, action)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
