package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nginxui/plugin-sdk-go/protocol"

	"github.com/ferensz/technitium-sync/internal/config"
	"github.com/ferensz/technitium-sync/internal/technitium"
)

// fakeHost is an in-memory nginx-ui host.
type fakeHost struct {
	mu           sync.Mutex
	settings     map[string]any
	sites        []protocol.HostSite
	files        map[string]string
	kv           map[string]json.RawMessage
	kvError      string
	kvWriteError string
	notes        []string
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		settings: map[string]any{
			config.KeyURL:        "http://dns.test:5380",
			config.KeyToken:      "tok",
			config.KeyZones:      []any{"example.com"},
			config.KeyTargetIPv4: "10.0.0.1",
			config.KeyOwnerID:    owner,
		},
		files: map[string]string{},
		kv:    map[string]json.RawMessage{},
	}
}

func (h *fakeHost) addSite(name, status, content string) {
	h.sites = append(h.sites, protocol.HostSite{Name: name, Status: status, ConfigFile: "sites-available/" + name})
	h.files["sites-available/"+name] = content
}

func (h *fakeHost) Ready() bool { return true }
func (h *fakeHost) Settings() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.settings
}
func (h *fakeHost) SitesList(context.Context) ([]protocol.HostSite, error) { return h.sites, nil }
func (h *fakeHost) NginxConfigGet(_ context.Context, path string) (string, error) {
	c, ok := h.files[path]
	if !ok {
		return "", errors.New("no such configuration file")
	}
	return c, nil
}
func (h *fakeHost) KVGet(_ context.Context, key string, out any) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if key == h.kvError {
		return false, errors.New("storage unavailable")
	}
	raw, ok := h.kv[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}
func (h *fakeHost) KVSet(_ context.Context, key string, v any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if key == h.kvWriteError {
		return errors.New("storage unavailable")
	}
	raw, err := json.Marshal(v)
	h.kv[key] = raw
	return err
}
func (h *fakeHost) Notify(_ context.Context, level, title, content string, _ any) error {
	h.notes = append(h.notes, level+": "+content)
	return nil
}

// fakeDNS is an in-memory Technitium server.
type fakeDNS struct {
	zones   []technitium.Zone
	records map[string][]technitium.Record
	calls   []string
	failOn  string
	addErr  func(technitium.AddRecord) error
	delErr  func(technitium.DeleteRecord) error
}

func newFakeDNS(zones ...string) *fakeDNS {
	f := &fakeDNS{records: map[string][]technitium.Record{}}
	for _, z := range zones {
		f.zones = append(f.zones, technitium.Zone{Name: z, Type: "Primary"})
	}
	return f
}

func (f *fakeDNS) CheckSession(context.Context) (technitium.Session, error) {
	return technitium.Session{Username: "sync", Version: "15.6.2"}, nil
}
func (f *fakeDNS) ListZones(context.Context) ([]technitium.Zone, error) { return f.zones, nil }
func (f *fakeDNS) ListZoneRecords(_ context.Context, z string) ([]technitium.Record, error) {
	return slices.Clone(f.records[z]), nil
}
func (f *fakeDNS) Add(_ context.Context, r technitium.AddRecord) error {
	f.calls = append(f.calls, fmt.Sprintf("add %s %s %s", r.Type, r.Domain, r.Value))
	if f.addErr != nil {
		if err := f.addErr(r); err != nil {
			return err
		}
	}
	if f.failOn != "" && strings.Contains(r.Domain, f.failOn) {
		return errors.New("boom")
	}
	data := technitium.RData{IPAddress: r.Value}
	if r.Type == "CNAME" {
		data = technitium.RData{CNAME: r.Value}
	}
	f.records[r.Zone] = append(f.records[r.Zone], technitium.Record{Name: r.Domain, Type: r.Type, TTL: r.TTL, Comments: r.Comments, RData: data})
	return nil
}
func (f *fakeDNS) Update(_ context.Context, r technitium.UpdateRecord) error {
	f.calls = append(f.calls, fmt.Sprintf("update %s %s %s->%s", r.Type, r.Domain, r.OldValue, r.NewValue))
	for i, rec := range f.records[r.Zone] {
		if rec.Name == r.Domain && rec.Type == r.Type && rec.Value() == r.OldValue {
			f.records[r.Zone][i] = technitium.Record{Name: r.Domain, Type: r.Type, TTL: r.TTL, Comments: r.Comments, RData: technitium.RData{IPAddress: r.NewValue}}
			return nil
		}
	}
	return errors.New("Cannot update record: the old record does not exists.")
}
func (f *fakeDNS) Delete(_ context.Context, r technitium.DeleteRecord) error {
	f.calls = append(f.calls, fmt.Sprintf("delete %s %s %s", r.Type, r.Domain, r.Value))
	if f.delErr != nil {
		if err := f.delErr(r); err != nil {
			return err
		}
	}
	recs := f.records[r.Zone]
	for i, rec := range recs {
		if rec.Name == r.Domain && rec.Type == r.Type && (r.Type == "CNAME" || rec.Value() == r.Value) {
			f.records[r.Zone] = slices.Delete(recs, i, i+1)
			return nil
		}
	}
	return errors.New("Cannot delete record: no such record exists.")
}

func newTestSyncer(h *fakeHost, d *fakeDNS) *Syncer {
	clock := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	return NewSyncer(h, func(config.Settings) (DNS, error) { return d, nil }, WithClock(func() time.Time { return clock }))
}

func run(t *testing.T, s *Syncer, opts RunOptions) *Result {
	t.Helper()
	res, err := s.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("run: %v (issues %+v)", err, res.Issues)
	}
	return res
}

func TestSyncerGeneratesAnOwnerIDPerInstallation(t *testing.T) {
	north, south := newFakeHost(), newFakeHost()
	delete(north.settings, config.KeyOwnerID)
	south.settings[config.KeyOwnerID] = ""
	north.addSite("north", "enabled", "server { server_name north.example.com; }")
	south.addSite("south", "enabled", "server { server_name south.example.com; }")
	dns := newFakeDNS("example.com")

	preview := run(t, newTestSyncer(north, dns), RunOptions{Preview: true})
	first := run(t, newTestSyncer(north, dns), RunOptions{})
	second := run(t, newTestSyncer(south, dns), RunOptions{})
	northID := first.Settings.OwnerID
	southID := second.Settings.OwnerID
	if northID == "" || southID == "" || northID == southID || northID == owner || southID == owner {
		t.Fatalf("want two distinct generated IDs, got north %q and south %q", northID, southID)
	}
	if preview.Settings.OwnerID != northID {
		t.Fatalf("owner changed between preview and sync: %q to %q", preview.Settings.OwnerID, northID)
	}
	dns.calls = nil
	if got := run(t, newTestSyncer(north, dns), RunOptions{}).Settings.OwnerID; got != northID {
		t.Fatalf("north owner after restart = %q, want %q", got, northID)
	}
	if got := run(t, newTestSyncer(south, dns), RunOptions{}).Settings.OwnerID; got != southID {
		t.Fatalf("south owner after restart = %q, want %q", got, southID)
	}
	if records := dns.records["example.com"]; len(dns.calls) != 0 || len(records) != 2 ||
		records[0].Comments != Tag(northID, "north") || records[1].Comments != Tag(southID, "south") {
		t.Fatalf("independent owners should keep both records: calls %v, records %+v", dns.calls, records)
	}
}

func TestSyncerKeepsSavedLegacyOwnerID(t *testing.T) {
	h := newFakeHost()
	h.addSite("shop", "enabled", "server { server_name shop.example.com; }")
	dns := newFakeDNS("example.com")
	dns.records["example.com"] = []technitium.Record{{
		Name: "shop.example.com", Type: "A", TTL: config.DefaultTTL, Comments: Tag("nginx-ui", "shop"),
		RData: technitium.RData{IPAddress: "10.0.0.1"},
	}}

	res := run(t, newTestSyncer(h, dns), RunOptions{})
	if res.Settings.OwnerID != "nginx-ui" || res.Counts[StateInSync] != 1 || len(dns.calls) != 0 {
		t.Fatalf("saved owner should keep its record: settings %+v, counts %v, calls %v", res.Settings, res.Counts, dns.calls)
	}
	if _, found := h.kv[kvDefaultOwnerID]; found {
		t.Fatal("generated a default despite the saved owner ID")
	}
}

func TestSyncerAbortsWhenDefaultOwnerIDCannotBeStored(t *testing.T) {
	h := newFakeHost()
	delete(h.settings, config.KeyOwnerID)
	h.kvWriteError = kvDefaultOwnerID
	s := NewSyncer(h, func(config.Settings) (DNS, error) {
		t.Fatal("connected to Technitium before storing the generated owner ID")
		return nil, nil
	})
	res, err := s.Run(context.Background(), RunOptions{})
	if err == nil || len(res.Issues) != 1 || !strings.Contains(res.Issues[0].Message, "save generated ID") {
		t.Fatalf("expected owner storage error, got issues %+v and error %v", res.Issues, err)
	}
}

func TestSyncerLifecycle(t *testing.T) {
	h := newFakeHost()
	d := newFakeDNS("example.com")
	h.addSite("shop", "enabled", "server { server_name www.example.com shop.example.com; }")
	h.addSite("off", "disabled", "server { server_name off.example.com; }")
	s := newTestSyncer(h, d)

	// First run creates records for the enabled site only.
	res := run(t, s, RunOptions{Trigger: "test"})
	if res.Counts[StateCreated] != 2 || len(d.records["example.com"]) != 2 {
		t.Fatalf("first run: counts %v, records %+v", res.Counts, d.records)
	}

	// Second run is a no-op.
	d.calls = nil
	res = run(t, s, RunOptions{})
	if len(d.calls) != 0 || res.Counts[StateInSync] != 2 {
		t.Fatalf("second run: calls %v counts %v", d.calls, res.Counts)
	}

	// Rename a name and add IPv6.
	h.files["sites-available/shop"] = "server { server_name www.example.com store.example.com; }"
	h.settings[config.KeyTargetIPv6] = "2001:db8::1"
	d.calls = nil
	run(t, s, RunOptions{})
	want := []string{
		"add A store.example.com 10.0.0.1",
		"add AAAA store.example.com 2001:db8::1",
		"add AAAA www.example.com 2001:db8::1",
		"delete A shop.example.com 10.0.0.1",
	}
	if !reflect.DeepEqual(d.calls, want) {
		t.Fatalf("rename calls:\n got  %q\n want %q", d.calls, want)
	}

	// Change the target address.
	h.settings[config.KeyTargetIPv4] = "10.0.0.2"
	d.calls = nil
	res = run(t, s, RunOptions{})
	if res.Counts[StateUpdated] != 2 {
		t.Fatalf("ip change: counts %v calls %v", res.Counts, d.calls)
	}

	// Disable the site: everything goes.
	h.sites[0].Status = "disabled"
	run(t, s, RunOptions{})
	if n := len(d.records["example.com"]); n != 0 {
		t.Fatalf("after disable %d records left: %+v", n, d.records)
	}
}

func TestSyncerDryRunAndPreview(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyDryRun] = true
	d := newFakeDNS("example.com")
	h.addSite("shop", "enabled", "server { server_name www.example.com; }")
	s := newTestSyncer(h, d)

	res := run(t, s, RunOptions{})
	if !res.DryRun || len(d.calls) != 0 || res.Counts[StatePending] != 1 {
		t.Fatalf("dry run wrote: calls %v counts %v", d.calls, res.Counts)
	}

	h.settings[config.KeyDryRun] = false
	before := s.Last()
	res = run(t, s, RunOptions{Preview: true})
	if len(d.calls) != 0 || !res.Preview || s.Last() != before {
		t.Fatalf("preview wrote or replaced the last result")
	}
}

func TestSyncerConflictIgnoreTakeoverAndNotify(t *testing.T) {
	h := newFakeHost()
	d := newFakeDNS("example.com")
	d.records["example.com"] = []technitium.Record{a("www.example.com", "192.0.2.1", "manual")}
	h.addSite("shop", "enabled", "server { server_name www.example.com; }")
	s := newTestSyncer(h, d)
	key := Key{"www.example.com", "A"}

	res := run(t, s, RunOptions{})
	if res.Counts[StateConflict] != 1 || len(d.calls) != 0 {
		t.Fatalf("conflict not detected: %v %v", res.Counts, d.calls)
	}
	if len(h.notes) != 1 {
		t.Fatalf("notes = %v, want one notification", h.notes)
	}

	// The same conflict does not notify again.
	run(t, s, RunOptions{})
	if len(h.notes) != 1 {
		t.Fatalf("repeated notification: %v", h.notes)
	}

	// Ignore it.
	if err := s.SetIgnored(context.Background(), key, true); err != nil {
		t.Fatal(err)
	}
	res = run(t, s, RunOptions{})
	if res.Counts[StateIgnored] != 1 {
		t.Fatalf("ignored not applied: %v", res.Counts)
	}

	// Stop ignoring, then take over once.
	if err := s.SetIgnored(context.Background(), key, false); err != nil {
		t.Fatal(err)
	}
	res = run(t, s, RunOptions{Takeover: []Key{key}})
	if res.Counts[StateTakenOver] != 1 {
		t.Fatalf("takeover not applied: %v calls %v", res.Counts, d.calls)
	}
	recs := d.records["example.com"]
	if len(recs) != 1 || recs[0].Value() != "10.0.0.1" {
		t.Fatalf("records after takeover: %+v", recs)
	}
	if _, _, ok := ParseTag(recs[0].Comments); !ok {
		t.Fatalf("taken over record is not tagged: %q", recs[0].Comments)
	}
}

func TestSyncerTakeoverSurvivesDryRun(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyDryRun] = true
	d := newFakeDNS("example.com")
	d.records["example.com"] = []technitium.Record{
		a("www.example.com", "10.0.0.1", "manual"),
		a("shop.example.com", "192.0.2.9", "manual"),
	}
	h.addSite("shop", "enabled", "server { server_name www.example.com shop.example.com; }")
	s := newTestSyncer(h, d)
	ctx := context.Background()
	www, shop := Key{"www.example.com", "A"}, Key{"shop.example.com", "A"}

	run(t, s, RunOptions{})
	notes := len(h.notes)

	// Take over www, then shop: www must stay pending, not flip back.
	for _, k := range []Key{www, shop} {
		if err := s.SetTakeover(ctx, k, true); err != nil {
			t.Fatal(err)
		}
		run(t, s, RunOptions{})
	}
	res := run(t, s, RunOptions{})
	if res.Counts[StatePending] != 2 || res.Counts[StateConflict] != 0 || len(d.calls) != 0 {
		t.Fatalf("dry-run takeovers: %v calls %v", res.Counts, d.calls)
	}
	if len(h.notes) != notes {
		t.Fatalf("takeover in dry-run notified again: %v", h.notes[notes:])
	}
	if keys, _ := s.Takeovers(ctx); len(keys) != 2 {
		t.Fatalf("saved takeovers = %v", keys)
	}

	// Cancel shop: back to conflict.
	if err := s.SetTakeover(ctx, shop, false); err != nil {
		t.Fatal(err)
	}
	res = run(t, s, RunOptions{})
	if res.Counts[StateConflict] != 1 || res.Counts[StatePending] != 1 {
		t.Fatalf("after cancel: %v", res.Counts)
	}

	// Leave dry-run: www is adopted in place and the request is cleared.
	h.settings[config.KeyDryRun] = false
	res = run(t, s, RunOptions{})
	if res.Counts[StateTakenOver] != 1 || !slices.Equal(d.calls, []string{"update A www.example.com 10.0.0.1->10.0.0.1"}) {
		t.Fatalf("apply: %v calls %v", res.Counts, d.calls)
	}
	if keys, _ := s.Takeovers(ctx); len(keys) != 0 {
		t.Fatalf("takeover not cleared: %v", keys)
	}
	if res = run(t, s, RunOptions{}); res.Counts[StateInSync] != 1 {
		t.Fatalf("adopted record not in sync: %v", res.Counts)
	}
}

func TestSyncerZoneRemovedCleansUp(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyZones] = []any{"example.com", "lan.test"}
	d := newFakeDNS("example.com", "lan.test")
	h.addSite("shop", "enabled", "server { server_name www.example.com app.lan.test; }")
	s := newTestSyncer(h, d)

	run(t, s, RunOptions{})
	if len(d.records["lan.test"]) != 1 {
		t.Fatalf("lan.test not populated: %+v", d.records)
	}

	h.settings[config.KeyZones] = []any{"example.com"}
	res := run(t, s, RunOptions{})
	if len(d.records["lan.test"]) != 0 {
		t.Fatalf("records left in removed zone: %+v", d.records["lan.test"])
	}
	if res.Counts[StateOutOfScope] != 1 {
		t.Errorf("app.lan.test should now be out of scope: %v", res.Counts)
	}

	// The zone is forgotten once it is clean.
	var st state
	if _, err := h.KVGet(context.Background(), kvState, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.ZoneScopes) != 1 {
		t.Fatalf("state zone scopes = %v", st.ZoneScopes)
	}
	for _, zones := range st.ZoneScopes {
		if !slices.Equal(zones, []string{"example.com"}) {
			t.Errorf("state zones = %v", zones)
		}
	}
}

func TestSyncerRetriesRemovedZoneCleanup(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyZones] = []any{"example.com", "lan.test"}
	h.addSite("shop", "enabled", "server { server_name app.lan.test; }")
	d := newFakeDNS("example.com", "lan.test")
	s := newTestSyncer(h, d)
	run(t, s, RunOptions{})

	h.settings[config.KeyZones] = []any{"example.com"}
	h.files["sites-available/shop"] = "server {"
	allZones := d.zones
	d.zones = d.zones[:1] // Temporarily hidden by Technitium permissions.
	run(t, s, RunOptions{})

	d.zones = allZones
	if res := run(t, s, RunOptions{}); res.Counts[StateKept] != 1 {
		t.Fatalf("former zone should still protect the unreadable site: %v", res.Counts)
	}
	h.files["sites-available/shop"] = "server { server_name app.lan.test; }"
	if res := run(t, s, RunOptions{}); res.Counts[StateDeleted] != 1 || len(d.records["lan.test"]) != 0 {
		t.Fatalf("former zone wasn't cleaned up after recovery: %v", res.Counts)
	}
}

func TestSyncerAbortsWhenIgnoreListCannotBeRead(t *testing.T) {
	h := newFakeHost()
	d := newFakeDNS("example.com")
	d.records["example.com"] = []technitium.Record{a("old.example.com", "10.0.0.1", tag("old"))}
	s := newTestSyncer(h, d)
	ctx := context.Background()
	if err := s.SetIgnored(ctx, Key{"old.example.com", "A"}, true); err != nil {
		t.Fatal(err)
	}
	h.kvError = kvIgnored
	res, err := s.Run(ctx, RunOptions{})
	if err == nil || len(res.Issues) != 1 || res.Issues[0].Kind != IssueHost || len(d.calls) != 0 {
		t.Fatalf("ignore failure: err=%v issues=%v DNS writes=%v", err, res.Issues, d.calls)
	}
}

func TestAddressTakeoverKeepsOldRecordUntilReady(t *testing.T) {
	h := newFakeHost()
	h.addSite("shop", "enabled", "server { server_name www.example.com; }")
	d := newFakeDNS("example.com")
	original := a("www.example.com", "192.0.2.1", "manual")
	d.records["example.com"] = []technitium.Record{original}
	s := newTestSyncer(h, d)
	ctx := context.Background()
	if err := s.SetTakeover(ctx, Key{original.Name, "A"}, true); err != nil {
		t.Fatal(err)
	}

	d.failOn = original.Name
	res := run(t, s, RunOptions{})
	if res.Counts[StateError] != 1 || !slices.Equal(d.records["example.com"], []technitium.Record{original}) {
		t.Fatalf("failed add removed the old address: %v", d.records)
	}

	d.failOn = ""
	d.delErr = func(technitium.DeleteRecord) error { return errors.New("delete temporarily failed") }
	res = run(t, s, RunOptions{})
	if res.Counts[StateError] != 1 || len(d.records["example.com"]) != 2 {
		t.Fatalf("failed cleanup should leave both addresses: %v", d.records)
	}

	d.delErr = nil
	res = run(t, s, RunOptions{})
	if records := d.records["example.com"]; res.Counts[StateTakenOver] != 1 || len(records) != 1 || records[0].Value() != "10.0.0.1" {
		t.Fatalf("takeover did not finish on retry: %v, %v", res.Counts, records)
	}
}

func TestCNAMEConversionRecoveryAfterRestart(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyConflictPolicy] = config.PolicyTakeover
	h.settings[config.KeyTargetIPv6] = "2001:db8::1"
	h.addSite("shop", "enabled", "server { server_name alias.example.com; }")
	d := newFakeDNS("example.com")
	original := cname("alias.example.com", "target.example.net")
	original.Comments = "manual alias"
	d.records["example.com"] = []technitium.Record{original}

	d.addErr = func(technitium.AddRecord) error { return errors.New("DNS unavailable after delete") }
	res := run(t, newTestSyncer(h, d), RunOptions{})
	if res.Counts[StateError] != 2 || len(d.records["example.com"]) != 0 {
		t.Fatalf("conversion should need recovery: %v, %v", res.Counts, d.records)
	}
	if !strings.Contains(res.Issues[0].Message, "CNAME recovery will retry") {
		t.Fatalf("recovery failure not reported: %v", res.Issues)
	}

	// If takeover is canceled before the plugin restarts, recovery must
	// still restore the alias without trying to convert it again.
	h.settings[config.KeyConflictPolicy] = config.PolicySkip
	d.addErr = nil
	d.calls = nil
	s := newTestSyncer(h, d)
	res = run(t, s, RunOptions{})
	if res.Counts[StateConflict] != 2 || !slices.Equal(d.records["example.com"], []technitium.Record{original}) {
		t.Fatalf("restart did not restore the original CNAME: %v, %v", res.Counts, d.records)
	}

	h.settings[config.KeyConflictPolicy] = config.PolicyTakeover
	d.calls = nil
	res = run(t, s, RunOptions{})
	want := []string{
		"delete CNAME alias.example.com target.example.net",
		"add A alias.example.com 10.0.0.1",
		"add AAAA alias.example.com 2001:db8::1",
	}
	if res.Counts[StateTakenOver] != 2 || !slices.Equal(d.calls, want) {
		t.Fatalf("dual-stack takeover: %v, %v", res.Counts, d.calls)
	}
}

func TestTakeoverQueuedDuringRunIsNotPruned(t *testing.T) {
	h := newFakeHost()
	h.addSite("shop", "enabled", "server { server_name new.example.com conflict.example.com; }")
	d := newFakeDNS("example.com")
	d.records["example.com"] = []technitium.Record{a("conflict.example.com", "192.0.2.1", "manual")}
	started, release := make(chan struct{}), make(chan struct{})
	d.addErr = func(technitium.AddRecord) error {
		close(started)
		<-release
		return nil
	}
	s := newTestSyncer(h, d)
	ctx := context.Background()
	runDone := make(chan error, 1)
	go func() {
		_, err := s.Run(ctx, RunOptions{})
		runDone <- err
	}()
	<-started
	key := Key{"conflict.example.com", "A"}
	queued := make(chan error, 1)
	go func() { queued <- s.SetTakeover(ctx, key, true) }()
	select {
	case err := <-queued:
		close(release)
		t.Fatalf("queue changed during an in-flight reconcile: %v", err)
	case <-time.After(25 * time.Millisecond):
		close(release)
	}
	if err := <-runDone; err != nil {
		t.Fatal(err)
	}
	if err := <-queued; err != nil {
		t.Fatal(err)
	}
	if keys, err := s.Takeovers(ctx); err != nil || !slices.Equal(keys, []Key{key}) {
		t.Fatalf("new takeover was lost: %v, %v", keys, err)
	}
}

func TestSyncerParseErrorKeepsRecords(t *testing.T) {
	h := newFakeHost()
	d := newFakeDNS("example.com")
	h.addSite("shop", "enabled", "server { server_name www.example.com; }")
	s := newTestSyncer(h, d)
	run(t, s, RunOptions{})

	h.files["sites-available/shop"] = "server { server_name www.example.com;"
	res := run(t, s, RunOptions{})
	if len(d.records["example.com"]) != 1 || res.Counts[StateKept] != 1 {
		t.Fatalf("record not kept on parse error: %+v counts %v", d.records, res.Counts)
	}
}

func TestSyncerBadConfigAborts(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyTargetIPv6] = "not-an-ip"
	d := newFakeDNS("example.com")
	s := newTestSyncer(h, d)
	res, err := s.Run(context.Background(), RunOptions{})
	if err == nil || len(res.Issues) == 0 || res.Issues[0].Kind != IssueConfig {
		t.Fatalf("expected config abort, got err=%v issues=%+v", err, res.Issues)
	}
	if len(h.notes) != 1 {
		t.Errorf("config problem not notified: %v", h.notes)
	}
}

func TestSyncerApplyFailureMarksRow(t *testing.T) {
	h := newFakeHost()
	d := newFakeDNS("example.com")
	d.failOn = "bad"
	h.addSite("shop", "enabled", "server { server_name bad.example.com good.example.com; }")
	s := newTestSyncer(h, d)
	res := run(t, s, RunOptions{})
	if res.Counts[StateError] != 1 || res.Counts[StateCreated] != 1 {
		t.Fatalf("counts = %v", res.Counts)
	}
}

func TestSyncerMissingZone(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyZones] = []any{"example.com", "missing.test"}
	d := newFakeDNS("example.com")
	s := newTestSyncer(h, d)
	res := run(t, s, RunOptions{})
	var missing bool
	for _, zc := range res.ZoneChecks {
		if zc.Zone == "missing.test" && zc.Status == ZoneMissing {
			missing = true
		}
	}
	if !missing {
		t.Errorf("zone checks = %+v", res.ZoneChecks)
	}
}

func TestCheckConnectionUsesSavedToken(t *testing.T) {
	h := newFakeHost()
	h.settings[config.KeyURL] = "https://DNS.test:443/base"
	var got config.Settings
	s := NewSyncer(h, func(c config.Settings) (DNS, error) {
		got = c
		return newFakeDNS("example.com"), nil
	})
	if _, zones, err := s.CheckConnection(context.Background(), "HTTPS://dns.test/base/", config.RedactedSecret, false); err != nil || len(zones) != 1 {
		t.Fatalf("check: %v %v", zones, err)
	}
	if got.URL != "https://DNS.test:443/base" || got.Token != "tok" || got.TLSSkipVerify {
		t.Errorf("connection = %+v, want saved connection", got)
	}
	for name, tc := range map[string]struct {
		url  string
		skip bool
	}{
		"scheme": {"http://dns.test:443/base", false},
		"host":   {"https://different.test/base", false},
		"port":   {"https://dns.test:5380/base", false},
		"path":   {"https://dns.test/other", false},
		"TLS":    {"https://dns.test/base", true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, token := range []string{"", config.RedactedSecret, "tok"} {
				got = config.Settings{}
				if _, _, err := s.CheckConnection(context.Background(), tc.url, token, tc.skip); !errors.Is(err, errNewToken) || got.URL != "" {
					t.Fatalf("changed connection should be rejected before creating a client: %v", err)
				}
			}
		})
	}
	if _, _, err := s.CheckConnection(context.Background(), "https://different.test/base", "fresh", true); err != nil ||
		got.URL != "https://different.test/base" || got.Token != "fresh" || !got.TLSSkipVerify {
		t.Errorf("changed connection with a new token was not used: %+v %v", got, err)
	}
	h.settings[config.KeyURL] = "https://dns.test/base/"
	run(t, newTestSyncer(h, newFakeDNS("example.com")), RunOptions{})
	h.settings[config.KeyURL] = "https://different.test/base"
	restarted := NewSyncer(h, func(config.Settings) (DNS, error) {
		t.Fatal("the TCP client was created with a token bound to the old URL")
		return nil, nil
	})
	if res, err := restarted.Run(context.Background(), RunOptions{}); err == nil || !strings.Contains(res.Issues[0].Message, "new API token") {
		t.Fatalf("reconcile after endpoint change: %+v, %v", res.Issues, err)
	}
	if _, _, err := restarted.CheckConnection(context.Background(), "https://different.test/base", "", false); !errors.Is(err, errNewToken) {
		t.Fatalf("check after endpoint change: %v", err)
	}
	h.settings[config.KeyToken] = "fresh"
	run(t, newTestSyncer(h, newFakeDNS("example.com")), RunOptions{})
}

func TestTriggerCoalesces(t *testing.T) {
	h := newFakeHost()
	d := newFakeDNS("example.com")
	var runs atomic.Int32
	s := NewSyncer(h, func(config.Settings) (DNS, error) { runs.Add(1); return d, nil }, WithDebounce(50*time.Millisecond))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Loop(ctx)
	for range 10 {
		s.Trigger("site.saved")
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.Last() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if runs := runs.Load(); runs < 1 || runs > 2 {
		t.Errorf("runs = %d, want 1 or 2 for 11 triggers", runs)
	}
}
