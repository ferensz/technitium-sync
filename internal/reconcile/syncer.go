package reconcile

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nginxui/plugin-sdk-go/protocol"

	"github.com/ferensz/technitium-sync/internal/config"
	"github.com/ferensz/technitium-sync/internal/servernames"
	"github.com/ferensz/technitium-sync/internal/technitium"
)

// Host is the part of the nginx-ui host API the syncer uses.
type Host interface {
	Ready() bool
	Settings() map[string]any
	SitesList(ctx context.Context) ([]protocol.HostSite, error)
	NginxConfigGet(ctx context.Context, path string) (string, error)
	KVGet(ctx context.Context, key string, out any) (bool, error)
	KVSet(ctx context.Context, key string, value any) error
	Notify(ctx context.Context, level, title, content string, details any) error
}

// DNS is the part of the Technitium client the syncer uses.
type DNS interface {
	CheckSession(ctx context.Context) (technitium.Session, error)
	ListZones(ctx context.Context) ([]technitium.Zone, error)
	ListZoneRecords(ctx context.Context, zone string) ([]technitium.Record, error)
	Add(ctx context.Context, r technitium.AddRecord) error
	Update(ctx context.Context, r technitium.UpdateRecord) error
	Delete(ctx context.Context, r technitium.DeleteRecord) error
}

// DNSFactory builds a DNS client for a configuration.
type DNSFactory func(s config.Settings) (DNS, error)

// NewTechnitiumClient is the production DNSFactory.
func NewTechnitiumClient(s config.Settings) (DNS, error) {
	return technitium.New(technitium.Options{BaseURL: s.URL, Token: s.Token, InsecureSkipVerify: s.TLSSkipVerify})
}

// Logger receives progress lines.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

type nopLogger struct{}

func (nopLogger) Infof(string, ...any)  {}
func (nopLogger) Warnf(string, ...any)  {}
func (nopLogger) Errorf(string, ...any) {}

// KV keys.
const (
	kvState          = "state"
	kvIgnored        = "ignored"
	kvTakeover       = "takeover"
	kvCredential     = "credential-binding"
	kvDefaultOwnerID = "default-owner-id"
)

// maxNotified bounds the fingerprints kept to avoid repeated notifications.
const maxNotified = 300

type state struct {
	// Zones are the zones the plugin managed in earlier runs, so records
	// left in a zone that was removed from the settings are cleaned up.
	Zones []string `json:"zones"`
	// ZoneScopes separates cleanup history by server and owner. Zones is
	// read only for migration from earlier versions.
	ZoneScopes map[string][]string `json:"zone_scopes,omitempty"`
	// Notified are fingerprints of the conflicts and issues already sent
	// as notifications.
	Notified []string `json:"notified"`
	// LastRun is a short summary of the last run.
	LastRun *runSummary `json:"last_run,omitempty"`
}

type runSummary struct {
	RanAt   time.Time      `json:"ran_at"`
	Trigger string         `json:"trigger"`
	DryRun  bool           `json:"dry_run"`
	Counts  map[string]int `json:"counts"`
	Issues  int            `json:"issues"`
}

// RunOptions tunes one run.
type RunOptions struct {
	// Trigger names what started the run, for the log and the UI.
	Trigger string
	// Preview plans without writing DNS, notifying or replacing the last result.
	Preview bool
	// Takeover holds one-shot takeovers for this run only, on top of the
	// saved takeover requests (see SetTakeover).
	Takeover []Key
}

// Syncer runs reconciles, one at a time.
type Syncer struct {
	host     Host
	newDNS   DNSFactory
	log      Logger
	now      func() time.Time
	debounce time.Duration

	runMu sync.Mutex
	kvMu  sync.Mutex

	resMu sync.RWMutex
	last  *Result

	trigger chan string
}

// Option configures a Syncer.
type Option func(*Syncer)

// WithLogger sets the logger.
func WithLogger(l Logger) Option { return func(s *Syncer) { s.log = l } }

// WithDebounce sets how long triggers are collected before a run starts.
func WithDebounce(d time.Duration) Option { return func(s *Syncer) { s.debounce = d } }

// WithClock replaces time.Now (tests).
func WithClock(now func() time.Time) Option { return func(s *Syncer) { s.now = now } }

// NewSyncer builds a Syncer.
func NewSyncer(host Host, newDNS DNSFactory, opts ...Option) *Syncer {
	s := &Syncer{
		host:     host,
		newDNS:   newDNS,
		log:      nopLogger{},
		now:      time.Now,
		debounce: 2 * time.Second,
		trigger:  make(chan string, 1),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Last returns the result of the last applied run, nil before the first.
func (s *Syncer) Last() *Result {
	s.resMu.RLock()
	defer s.resMu.RUnlock()
	return s.last
}

// Trigger asks the background loop for a run. Triggers that arrive while one
// is pending are merged into it.
func (s *Syncer) Trigger(reason string) {
	select {
	case s.trigger <- reason:
	default:
	}
}

// Loop waits until the host is ready, runs once, then serves triggers until
// ctx ends.
func (s *Syncer) Loop(ctx context.Context) {
	for !s.host.Ready() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
	s.Trigger("startup")

	for {
		var reasons []string
		select {
		case <-ctx.Done():
			return
		case r := <-s.trigger:
			reasons = append(reasons, r)
		}

		timer := time.NewTimer(s.debounce)
	collect:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case r := <-s.trigger:
				if !slices.Contains(reasons, r) {
					reasons = append(reasons, r)
				}
			case <-timer.C:
				break collect
			}
		}

		runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		if _, err := s.Run(runCtx, RunOptions{Trigger: strings.Join(reasons, ", ")}); err != nil {
			s.log.Errorf("sync failed: %v", err)
		}
		cancel()
	}
}

// errAborted marks a run that stopped before planning; the Result explains why.
var errAborted = errors.New("sync aborted")

// Run performs one reconcile and returns its result. The error is non nil
// when the run could not plan at all; the result then carries the issues.
func (s *Syncer) Run(ctx context.Context, opts RunOptions) (*Result, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()

	start := s.now()
	res := &Result{RanAt: start, Trigger: opts.Trigger, Preview: opts.Preview, Counts: map[string]int{}}
	err := s.run(ctx, opts, res)
	res.DurationMs = s.now().Sub(start).Milliseconds()
	finish(res)

	if !opts.Preview && err == nil {
		s.pruneTakeovers(ctx, res)
	}
	if !opts.Preview {
		s.afterRun(ctx, res)
		s.resMu.Lock()
		s.last = res
		s.resMu.Unlock()
		s.log.Infof("sync (%s) done: %s", opts.Trigger, summarize(res))
	}
	return res, err
}

func (s *Syncer) run(ctx context.Context, opts RunOptions, res *Result) error {
	if !s.host.Ready() {
		res.Issues = append(res.Issues, Issue{Kind: IssueHost, Severity: SeverityError, Message: "nginx-ui is not ready yet"})
		return errAborted
	}

	cfg, err := config.Parse(s.host.Settings())
	if err != nil {
		for _, e := range splitErrors(err) {
			res.Issues = append(res.Issues, Issue{Kind: IssueConfig, Severity: SeverityError, Message: e})
		}
		return errAborted
	}
	if cfg.OwnerID == "" {
		cfg.OwnerID, err = s.defaultOwnerID(ctx)
		if err != nil {
			return storageIssue(res, "resolve default owner ID", err)
		}
	}
	res.DryRun = cfg.DryRun || opts.Preview
	res.Settings = &SettingsSummary{
		URL: cfg.URL, Zones: cfg.Zones, TargetIPv4: cfg.TargetIPv4, TargetIPv6: cfg.TargetIPv6,
		TTL: cfg.TTL, ConflictPolicy: cfg.ConflictPolicy, OwnerID: cfg.OwnerID, DryRun: cfg.DryRun,
	}

	if err := s.bindSavedCredential(ctx, cfg); err != nil {
		res.Issues = append(res.Issues, Issue{Kind: IssueConfig, Severity: SeverityError, Message: err.Error()})
		return errAborted
	}
	dns, err := s.newDNS(cfg)
	if err != nil {
		res.Issues = append(res.Issues, Issue{Kind: IssueConfig, Severity: SeverityError, Message: err.Error()})
		return errAborted
	}

	// Zones: which configured zones exist and can be written.
	allZones, err := dns.ListZones(ctx)
	if err != nil {
		res.Issues = append(res.Issues, Issue{Kind: IssueAPI, Severity: SeverityError, Message: "list zones: " + err.Error()})
		return errAborted
	}
	zoneByName := map[string]technitium.Zone{}
	for _, z := range allZones {
		zoneByName[z.Name] = z
	}
	configured := map[string]bool{}
	for _, z := range cfg.Zones {
		configured[z] = true
	}

	var infos []ZoneInfo
	var managed []string
	for _, z := range allZones {
		if z.Name == "" {
			continue
		}
		info := ZoneInfo{Name: z.Name}
		if configured[z.Name] {
			if z.Writable() {
				info.Managed = true
				managed = append(managed, z.Name)
			} else {
				info.Reason = fmt.Sprintf("%s zones cannot be written", z.Type)
			}
		}
		infos = append(infos, info)
	}
	for _, name := range cfg.Zones {
		z, ok := zoneByName[name]
		check := ZoneCheck{Zone: name, Status: ZoneOK}
		switch {
		case !ok:
			check.Status = ZoneMissing
			check.Message = "the zone does not exist on the Technitium server"
		case !z.Writable():
			check.Status, check.Type = ZoneNotWritable, z.Type
			check.Message = fmt.Sprintf("%s zones cannot be written; use a Primary or Forwarder zone", z.Type)
		default:
			check.Type, check.Disabled = z.Type, z.Disabled
			if z.Disabled {
				check.Message = "the zone is disabled in Technitium"
			}
		}
		if check.Status != ZoneOK {
			res.Issues = append(res.Issues, Issue{Kind: IssueZone, Severity: SeverityWarning, Name: name, Message: fmt.Sprintf("zone %s: %s", name, check.Message)})
		}
		res.ZoneChecks = append(res.ZoneChecks, check)
	}

	// Sites: the names of every enabled site.
	sites, err := s.host.SitesList(ctx)
	if err != nil {
		res.Issues = append(res.Issues, Issue{Kind: IssueHost, Severity: SeverityError, Message: "list sites: " + err.Error()})
		return errAborted
	}
	var siteNames []SiteNames
	keepSites := map[string]bool{}
	for _, site := range sites {
		if site.Status != "enabled" && site.Status != "maintenance" {
			continue
		}
		content, err := s.host.NginxConfigGet(ctx, site.ConfigFile)
		if err != nil {
			keepSites[site.Name] = true
			res.Issues = append(res.Issues, Issue{Kind: IssueParse, Severity: SeverityWarning, Site: site.Name,
				Message: fmt.Sprintf("read %s: %v; its records are kept", site.ConfigFile, err)})
			continue
		}
		ex, err := servernames.Extract(content)
		if err != nil {
			keepSites[site.Name] = true
			res.Issues = append(res.Issues, Issue{Kind: IssueParse, Severity: SeverityWarning, Site: site.Name,
				Message: fmt.Sprintf("site %s: %v; its records are kept", site.Name, err)})
			continue
		}
		siteNames = append(siteNames, SiteNames{Site: site.Name, Names: ex.Names})
	}

	desired, outOfScope, dupIssues := BuildDesired(siteNames, infos, cfg.TargetIPv4, cfg.TargetIPv6)
	res.Issues = append(res.Issues, dupIssues...)

	st, err := s.loadState(ctx)
	if err != nil {
		return storageIssue(res, "read zone history", err)
	}
	ignoredKeys, err := s.Ignored(ctx)
	if err != nil {
		return storageIssue(res, "read ignore list", err)
	}
	takeoverKeys, err := s.Takeovers(ctx)
	if err != nil {
		return storageIssue(res, "read takeover list", err)
	}
	ignored := keySet(ignoredKeys)
	takeover := keySet(takeoverKeys)
	for _, k := range opts.Takeover {
		takeover[k] = true
	}

	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.URL+"\x00"+cfg.OwnerID)))
	previous := st.ZoneScopes[scope]
	if st.ZoneScopes == nil {
		previous = st.Zones
	}
	if !opts.Preview {
		if st.ZoneScopes == nil {
			st.ZoneScopes = map[string][]string{}
		}
		st.ZoneScopes[scope] = mergeZones(previous, managed)
		st.Zones = nil
		// Record the zones before the first DNS write, so an interrupted
		// run can still clean them up if the settings change.
		if err := s.host.KVSet(ctx, kvState, st); err != nil {
			return storageIssue(res, "save zone history", err)
		}
	}

	journal, err := s.loadCNAMERecovery(ctx, cfg.URL)
	if err != nil {
		return storageIssue(res, "read CNAME recovery", err)
	}
	if journal.record != nil {
		if res.DryRun {
			res.Issues = append(res.Issues, Issue{Kind: IssueAPI, Severity: SeverityError,
				Name: journal.record.Record.Name, Message: "an interrupted CNAME conversion needs recovery before the next live sync"})
			return errAborted
		}
		if err := journal.recover(ctx, dns); err != nil {
			res.Issues = append(res.Issues, Issue{Kind: IssueApply, Severity: SeverityError, Message: "recover CNAME: " + err.Error()})
			return errAborted
		}
	}

	// Records: managed zones plus earlier managed zones that still exist.
	toRead := slices.Clone(managed)
	for _, z := range previous {
		if slices.Contains(toRead, z) {
			continue
		}
		if zi, ok := zoneByName[z]; !ok || !zi.Writable() {
			res.Issues = append(res.Issues, Issue{Kind: IssueZone, Severity: SeverityWarning, Name: z,
				Message: fmt.Sprintf("cleanup for zone %s is paused: the zone is missing, inaccessible or not writable", z)})
			continue
		}
		toRead = append(toRead, z)
	}
	slices.Sort(toRead)
	records := map[string][]technitium.Record{}
	unreadable := map[string]bool{}
	for _, z := range toRead {
		recs, err := dns.ListZoneRecords(ctx, z)
		if err != nil {
			unreadable[z] = true
			res.Issues = append(res.Issues, Issue{Kind: IssueAPI, Severity: SeverityError, Name: z, Message: fmt.Sprintf("read zone %s: %v", z, err)})
			for i := range res.ZoneChecks {
				if res.ZoneChecks[i].Zone == z {
					res.ZoneChecks[i].Status = ZoneUnreadable
					res.ZoneChecks[i].Message = err.Error()
				}
			}
			continue
		}
		records[z] = recs
	}

	plan := BuildPlan(PlanInput{
		Desired:         desired,
		Records:         records,
		UnreadableZones: unreadable,
		OwnerID:         cfg.OwnerID,
		TTL:             cfg.TTL,
		TakeoverAll:     cfg.ConflictPolicy == config.PolicyTakeover,
		Takeover:        takeover,
		Ignored:         ignored,
		KeepSites:       keepSites,
	})
	res.Rows = append(plan.Rows, outOfScope...)
	res.Changes = plan.Changes

	if !res.DryRun {
		s.apply(ctx, dns, journal, res)
	}

	if !opts.Preview {
		// Remember the managed zones, and keep earlier ones only while they
		// still hold records of ours.
		next := slices.Clone(managed)
		for _, z := range previous {
			if slices.Contains(next, z) {
				continue
			}
			if _, read := records[z]; !read || pendingIn(res.Changes, z) || retainedIn(res.Rows, z) {
				next = append(next, z)
			}
		}
		slices.Sort(next)
		st.ZoneScopes[scope] = next
		if err := s.host.KVSet(ctx, kvState, st); err != nil {
			res.Issues = append(res.Issues, Issue{Kind: IssueHost, Severity: SeverityError, Message: "save zone history: " + err.Error()})
		}
	}
	return nil
}

// defaultOwnerID loads or creates the installation's owner ID under runMu.
func (s *Syncer) defaultOwnerID(ctx context.Context) (string, error) {
	var owner string
	found, err := s.host.KVGet(ctx, kvDefaultOwnerID, &owner)
	if err != nil {
		return "", fmt.Errorf("read stored ID: %w", err)
	}
	if found {
		if owner == "" {
			return "", errors.New("stored ID is empty")
		}
		if err := config.ValidateOwnerID(owner); err != nil {
			return "", err
		}
		return owner, nil
	}
	owner = "nginx-ui-" + strings.ToLower(rand.Text())
	if err := s.host.KVSet(ctx, kvDefaultOwnerID, owner); err != nil {
		return "", fmt.Errorf("save generated ID: %w", err)
	}
	return owner, nil
}

func storageIssue(res *Result, action string, err error) error {
	res.Issues = append(res.Issues, Issue{Kind: IssueHost, Severity: SeverityError, Message: action + ": " + err.Error()})
	return errAborted
}

func mergeZones(a, b []string) []string {
	out := append(slices.Clone(a), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

func retainedIn(rows []Row, zone string) bool {
	return slices.ContainsFunc(rows, func(r Row) bool {
		return r.Zone == zone && (r.State == StateIgnored || r.State == StateKept)
	})
}

// pendingIn reports whether a change for zone was not applied.
func pendingIn(changes []Change, zone string) bool {
	for _, c := range changes {
		if c.Zone == zone && c.Status != ChangeApplied {
			return true
		}
	}
	return false
}

// apply writes the planned changes in order. A failure in one RRset skips the
// rest of that RRset but not the others.
func (s *Syncer) apply(ctx context.Context, dns DNS, journal *cnameRecovery, res *Result) {
	failed := map[string]string{}
	for i := range res.Changes {
		c := &res.Changes[i]
		if failed[c.group] != "" {
			c.Status = ChangeSkipped
			c.Error = failed[c.group]
			continue
		}
		if c.cname != nil {
			if err := journal.begin(ctx, dns, c.Zone, *c.cname); err != nil {
				s.applyFailure(res, c, failed, err)
				continue
			}
		}
		var err error
		switch c.Kind {
		case ChangeAdd:
			err = dns.Add(ctx, technitium.AddRecord{Zone: c.Zone, Domain: c.Name, Type: c.Type, Value: c.Value, TTL: c.TTL, Comments: c.comments})
		case ChangeUpdate:
			err = dns.Update(ctx, technitium.UpdateRecord{Zone: c.Zone, Domain: c.Name, Type: c.Type, OldValue: c.OldValue, NewValue: c.Value, TTL: c.TTL, Comments: c.comments})
		case ChangeDelete:
			err = dns.Delete(ctx, technitium.DeleteRecord{Zone: c.Zone, Domain: c.Name, Type: c.Type, Value: c.OldValue})
		}
		if err != nil {
			if journal.matches(c) {
				// A timed-out request may have succeeded. Check DNS before
				// restoring, with time to recover even if the caller left.
				recoveryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
				if recoveryErr := journal.recover(recoveryCtx, dns); recoveryErr != nil {
					err = fmt.Errorf("%w; CNAME recovery will retry: %v", err, recoveryErr)
				}
				cancel()
			}
			s.applyFailure(res, c, failed, err)
			continue
		}
		c.Status = ChangeApplied
		if c.Kind != ChangeDelete && journal.matches(c) {
			if err := journal.clear(ctx); err != nil {
				res.Issues = append(res.Issues, Issue{Kind: IssueHost, Severity: SeverityError, Message: err.Error()})
			}
		}
		s.log.Infof("%s %s %s in %s (%s) %s", c.Kind, c.Type, c.Name, c.Zone, c.Reason, changeValue(c))
	}
}

func (s *Syncer) applyFailure(res *Result, c *Change, failed map[string]string, err error) {
	c.Status, c.Error = ChangeFailed, err.Error()
	failed[c.group] = c.Error
	res.Issues = append(res.Issues, Issue{Kind: IssueApply, Severity: SeverityError, Name: c.Name, Site: c.Site,
		Message: fmt.Sprintf("%s %s %s: %v", c.Kind, c.Type, c.Name, err)})
	s.log.Warnf("%s %s %s in %s failed: %v", c.Kind, c.Type, c.Name, c.Zone, err)
}

func changeValue(c *Change) string {
	switch {
	case c.Kind == ChangeUpdate && c.OldValue != c.Value:
		return c.OldValue + " -> " + c.Value
	case c.Kind == ChangeDelete:
		return c.OldValue
	default:
		return c.Value
	}
}

// finish derives the row states from the change statuses and counts them.
func finish(res *Result) {
	type agg struct {
		planned, applied, failed int
		kinds                    []ChangeKind
		takeover                 bool
		err                      string
	}
	byRow := map[int]*agg{}
	for _, c := range res.Changes {
		a := byRow[c.row]
		if a == nil {
			a = &agg{}
			byRow[c.row] = a
		}
		switch c.Status {
		case ChangePlanned:
			a.planned++
		case ChangeApplied:
			a.applied++
		case ChangeFailed, ChangeSkipped:
			a.failed++
			if c.Error != "" && a.err == "" {
				a.err = c.Error
			}
		}
		a.kinds = append(a.kinds, c.Kind)
		if strings.HasPrefix(c.Reason, "take over") {
			a.takeover = true
		}
	}
	for idx, a := range byRow {
		if idx < 0 || idx >= len(res.Rows) {
			continue
		}
		r := &res.Rows[idx]
		switch {
		case a.failed > 0:
			r.State = StateError
			r.Message = a.err
		case a.planned > 0:
			r.State = StatePending
		case a.takeover:
			r.State = StateTakenOver
		case slices.Contains(a.kinds, ChangeAdd):
			r.State = StateCreated
		case slices.Contains(a.kinds, ChangeUpdate):
			r.State = StateUpdated
		default:
			r.State = StateDeleted
		}
	}
	for _, r := range res.Rows {
		res.Counts[r.State]++
	}
	if res.ZoneChecks == nil {
		res.ZoneChecks = []ZoneCheck{}
	}
	if res.Rows == nil {
		res.Rows = []Row{}
	}
	if res.Changes == nil {
		res.Changes = []Change{}
	}
	if res.Issues == nil {
		res.Issues = []Issue{}
	}
}

func summarize(res *Result) string {
	keys := make([]string, 0, len(res.Counts))
	for k := range res.Counts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys)+1)
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, res.Counts[k]))
	}
	if len(res.Issues) > 0 {
		parts = append(parts, fmt.Sprintf("issues=%d", len(res.Issues)))
	}
	if res.DryRun {
		parts = append(parts, "dry-run")
	}
	if len(parts) == 0 {
		return "nothing to do"
	}
	return strings.Join(parts, " ")
}

// afterRun persists the summary and notifies about new conflicts and issues.
func (s *Syncer) afterRun(ctx context.Context, res *Result) {
	s.kvMu.Lock()
	defer s.kvMu.Unlock()

	var st state
	if _, err := s.host.KVGet(ctx, kvState, &st); err != nil {
		s.log.Warnf("read state: %v", err)
		return
	}

	var current []string
	var fresh []string
	known := map[string]bool{}
	for _, f := range st.Notified {
		known[f] = true
	}
	add := func(fp, line string) {
		if slices.Contains(current, fp) {
			return
		}
		current = append(current, fp)
		if !known[fp] {
			fresh = append(fresh, line)
		}
	}
	for _, r := range res.Rows {
		if r.State == StateConflict {
			add("conflict:"+r.Name+"/"+r.Type, fmt.Sprintf("Conflict: %s %s already has an unmanaged record (%s)", r.Type, r.Name, strings.Join(r.Actual, ", ")))
		}
	}
	for _, is := range res.Issues {
		add("issue:"+is.Kind+":"+is.Message, is.Message)
	}

	if len(fresh) > 0 {
		level := "warning"
		for _, is := range res.Issues {
			if is.Severity == SeverityError {
				level = "error"
			}
		}
		content := fresh[0]
		if len(fresh) > 1 {
			content = fmt.Sprintf("%s (and %d more, see DNS > Technitium Sync)", fresh[0], len(fresh)-1)
		}
		if err := s.host.Notify(ctx, level, "Technitium DNS Sync", content, fresh); err != nil {
			s.log.Warnf("notify: %v", err)
		}
	}

	if len(current) > maxNotified {
		current = current[:maxNotified]
	}
	st.Notified = current
	st.LastRun = &runSummary{RanAt: res.RanAt, Trigger: res.Trigger, DryRun: res.DryRun, Counts: res.Counts, Issues: len(res.Issues)}
	if err := s.host.KVSet(ctx, kvState, st); err != nil {
		s.log.Warnf("write state: %v", err)
	}
}

func (s *Syncer) loadState(ctx context.Context) (state, error) {
	var st state
	_, err := s.host.KVGet(ctx, kvState, &st)
	return st, err
}

func keySet(keys []Key) map[Key]bool {
	out := make(map[Key]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// Ignored returns the ignore list.
func (s *Syncer) Ignored(ctx context.Context) ([]Key, error) {
	s.kvMu.Lock()
	defer s.kvMu.Unlock()
	var keys []Key
	if _, err := s.host.KVGet(ctx, kvIgnored, &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// SetIgnored adds key to or removes it from the ignore list.
func (s *Syncer) SetIgnored(ctx context.Context, key Key, ignore bool) error {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.kvMu.Lock()
	defer s.kvMu.Unlock()
	var keys []Key
	if _, err := s.host.KVGet(ctx, kvIgnored, &keys); err != nil {
		return err
	}
	idx := slices.Index(keys, key)
	switch {
	case ignore && idx < 0:
		keys = append(keys, key)
	case !ignore && idx >= 0:
		keys = slices.Delete(keys, idx, idx+1)
	default:
		return nil
	}
	slices.SortFunc(keys, compareKeys)
	return s.host.KVSet(ctx, kvIgnored, keys)
}

// Takeovers returns the saved takeover requests.
func (s *Syncer) Takeovers(ctx context.Context) ([]Key, error) {
	s.kvMu.Lock()
	defer s.kvMu.Unlock()
	var keys []Key
	if _, err := s.host.KVGet(ctx, kvTakeover, &keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// SetTakeover saves or cancels a takeover request. A saved request is applied
// by every run until the record is ours, so it survives dry-run.
func (s *Syncer) SetTakeover(ctx context.Context, key Key, on bool) error {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.kvMu.Lock()
	defer s.kvMu.Unlock()
	var keys []Key
	if _, err := s.host.KVGet(ctx, kvTakeover, &keys); err != nil {
		return err
	}
	idx := slices.Index(keys, key)
	switch {
	case on && idx < 0:
		keys = append(keys, key)
	case !on && idx >= 0:
		keys = slices.Delete(keys, idx, idx+1)
	default:
		return nil
	}
	slices.SortFunc(keys, compareKeys)
	return s.host.KVSet(ctx, kvTakeover, keys)
}

// pruneTakeovers drops the takeover requests that are done or moot: kept are
// only those whose record is still waiting (pending in dry-run) or failed.
func (s *Syncer) pruneTakeovers(ctx context.Context, res *Result) {
	waiting := map[Key]bool{}
	for _, r := range res.Rows {
		if r.Desired == "" || (r.State != StatePending && r.State != StateError) {
			continue
		}
		// An error row without the flag is an unreadable zone: keep the
		// request for the next run.
		if r.TakeoverRequested || r.State == StateError {
			waiting[Key{r.Name, r.Type}] = true
		}
	}

	s.kvMu.Lock()
	defer s.kvMu.Unlock()
	var keys []Key
	if _, err := s.host.KVGet(ctx, kvTakeover, &keys); err != nil {
		s.log.Warnf("read takeover list: %v", err)
		return
	}
	kept := slices.DeleteFunc(slices.Clone(keys), func(k Key) bool { return !waiting[k] })
	if len(kept) == len(keys) {
		return
	}
	if err := s.host.KVSet(ctx, kvTakeover, kept); err != nil {
		s.log.Warnf("write takeover list: %v", err)
	}
}

// CheckConnection tests a URL and token and lists the zones. Only the saved
// destination may be checked without supplying a new token.
func (s *Syncer) CheckConnection(ctx context.Context, url, token string, skipVerify bool) (technitium.Session, []technitium.Zone, error) {
	cfg := config.Connection(map[string]any{config.KeyURL: url, config.KeyToken: token, config.KeyTLSSkipVerify: skipVerify})
	if err := config.ValidateURL(cfg.URL); err != nil {
		return technitium.Session{}, nil, err
	}
	saved := config.Connection(s.host.Settings())
	if cfg.Token == "" || cfg.Token == config.RedactedSecret || cfg.Token == saved.Token {
		if cfg.TLSSkipVerify != saved.TLSSkipVerify || !config.SameEndpoint(cfg.URL, saved.URL) {
			return technitium.Session{}, nil, errNewToken
		}
		cfg = saved
		if err := s.bindSavedCredential(ctx, cfg); err != nil {
			return technitium.Session{}, nil, err
		}
	}
	dns, err := s.newDNS(cfg)
	if err != nil {
		return technitium.Session{}, nil, err
	}
	sess, err := dns.CheckSession(ctx)
	if err != nil {
		return technitium.Session{}, nil, err
	}
	zones, err := dns.ListZones(ctx)
	if err != nil {
		return sess, nil, err
	}
	return sess, zones, nil
}

var errNewToken = errors.New("enter a new API token when changing the Technitium URL or TLS verification")

// Bind a fingerprint before using any saved token, including settings saved
// through the host's generic API or loaded after a restart.
func (s *Syncer) bindSavedCredential(ctx context.Context, cfg config.Settings) error {
	s.kvMu.Lock()
	defer s.kvMu.Unlock()
	current := config.Connection(s.host.Settings())
	if cfg.URL != current.URL || cfg.Token != current.Token || cfg.TLSSkipVerify != current.TLSSkipVerify {
		return errors.New("Technitium connection settings changed; retry with the current settings")
	}
	if cfg.Token == "" || cfg.Token == config.RedactedSecret {
		return errors.New("the Technitium API token is required")
	}

	type destination struct {
		URL           string `json:"url"`
		TLSSkipVerify bool   `json:"tls_skip_verify"`
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.Token)))
	next := destination{cfg.URL, cfg.TLSSkipVerify}
	bindings := map[string]destination{}
	if _, err := s.host.KVGet(ctx, kvCredential, &bindings); err != nil {
		return fmt.Errorf("read Technitium credential binding: %w", err)
	}
	if saved, ok := bindings[fingerprint]; ok {
		if saved.TLSSkipVerify != next.TLSSkipVerify || !config.SameEndpoint(saved.URL, next.URL) {
			return errNewToken
		}
		return nil
	}
	if bindings == nil {
		bindings = map[string]destination{}
	}
	bindings[fingerprint] = next
	if err := s.host.KVSet(ctx, kvCredential, bindings); err != nil {
		return fmt.Errorf("save Technitium credential binding: %w", err)
	}
	return nil
}

func splitErrors(err error) []string {
	var out []string
	for line := range strings.SplitSeq(err.Error(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}
