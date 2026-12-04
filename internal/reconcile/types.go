// Package reconcile computes and applies the difference between the DNS
// records the enabled nginx-ui sites need and the records Technitium holds.
//
// Every run is a full, idempotent reconcile. Records the plugin manages are
// recognised by an ownership tag in their Technitium comment, so the plugin
// keeps no record state of its own and survives restarts, missed events and
// deleted or renamed sites.
package reconcile

import (
	"strings"
	"time"

	"github.com/ferensz/technitium-sync/internal/technitium"
)

// Key identifies one managed RRset: an owner name and a record type.
type Key struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

func (k Key) String() string { return k.Name + "/" + k.Type }

// Row states shown in the UI.
const (
	StateInSync     = "in_sync"
	StatePending    = "pending"
	StateCreated    = "created"
	StateUpdated    = "updated"
	StateDeleted    = "deleted"
	StateTakenOver  = "taken_over"
	StateConflict   = "conflict"
	StateIgnored    = "ignored"
	StateOutOfScope = "out_of_scope"
	StateKept       = "kept"
	StateError      = "error"
)

// Row is one line of the status table.
type Row struct {
	Name    string   `json:"name"`
	Type    string   `json:"type,omitempty"`
	Zone    string   `json:"zone,omitempty"`
	Site    string   `json:"site,omitempty"`
	Desired string   `json:"desired,omitempty"`
	Actual  []string `json:"actual,omitempty"`
	State   string   `json:"state"`
	Message string   `json:"message,omitempty"`
	// TakeoverRequested marks a row taken over because a user asked for it
	// (not the global policy); the request is kept until it is applied.
	TakeoverRequested bool `json:"takeover_requested,omitempty"`
	TakeoverBlocked   bool `json:"takeover_blocked,omitempty"`
}

// ChangeKind is the kind of a planned record change.
type ChangeKind string

// Change kinds.
const (
	ChangeAdd    ChangeKind = "add"
	ChangeUpdate ChangeKind = "update"
	ChangeDelete ChangeKind = "delete"
)

// Change statuses.
const (
	ChangePlanned = "planned"
	ChangeApplied = "applied"
	ChangeFailed  = "failed"
	ChangeSkipped = "skipped"
)

// Change is one Technitium API write.
type Change struct {
	Kind     ChangeKind `json:"kind"`
	Zone     string     `json:"zone"`
	Name     string     `json:"name"`
	Type     string     `json:"type"`
	OldValue string     `json:"old_value,omitempty"`
	Value    string     `json:"value,omitempty"`
	TTL      int        `json:"ttl,omitempty"`
	Site     string     `json:"site,omitempty"`
	Reason   string     `json:"reason"`
	Status   string     `json:"status"`
	Error    string     `json:"error,omitempty"`

	comments string
	row      int
	group    string
	cname    *technitium.Record // Original alias to journal before conversion.
}

// Issue severities.
const (
	SeverityWarning = "warning"
	SeverityError   = "error"
)

// Issue kinds.
const (
	IssueConfig    = "config"
	IssueAPI       = "api"
	IssueZone      = "zone"
	IssueParse     = "parse"
	IssueDuplicate = "duplicate"
	IssueApply     = "apply"
	IssueHost      = "host"
)

// Issue is a problem found during a run.
type Issue struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Site     string `json:"site,omitempty"`
	Name     string `json:"name,omitempty"`
}

// Zone check statuses.
const (
	ZoneOK          = "ok"
	ZoneMissing     = "missing"
	ZoneNotWritable = "not_writable"
	ZoneUnreadable  = "unreadable"
)

// ZoneCheck reports the state of one configured zone.
type ZoneCheck struct {
	Zone     string `json:"zone"`
	Status   string `json:"status"`
	Type     string `json:"type,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	Message  string `json:"message,omitempty"`
}

// SettingsSummary is the non secret part of the settings a run used.
type SettingsSummary struct {
	URL            string   `json:"url"`
	Zones          []string `json:"zones"`
	TargetIPv4     string   `json:"target_ipv4"`
	TargetIPv6     string   `json:"target_ipv6,omitempty"`
	TTL            int      `json:"ttl"`
	ConflictPolicy string   `json:"conflict_policy"`
	OwnerID        string   `json:"owner_id"`
	DryRun         bool     `json:"dry_run"`
}

// Result is the outcome of one run, as the UI shows it.
type Result struct {
	RanAt      time.Time        `json:"ran_at"`
	DurationMs int64            `json:"duration_ms"`
	Trigger    string           `json:"trigger"`
	DryRun     bool             `json:"dry_run"`
	Preview    bool             `json:"preview"`
	Settings   *SettingsSummary `json:"settings,omitempty"`
	ZoneChecks []ZoneCheck      `json:"zone_checks"`
	Rows       []Row            `json:"rows"`
	Changes    []Change         `json:"changes"`
	Issues     []Issue          `json:"issues"`
	Counts     map[string]int   `json:"counts"`
}

// ManagedBy is the value of the managed-by field of the ownership tag.
const ManagedBy = "nginx-ui-technitium-sync"

// maxComment is the Technitium limit for record comments.
const maxComment = 255

// Tag builds the comment that marks a record as managed by owner for site.
func Tag(owner, site string) string {
	site = strings.Map(func(r rune) rune {
		if r == ';' || r == '\n' || r == '\r' {
			return '_'
		}
		return r
	}, site)
	tag := "managed-by=" + ManagedBy + "; owner=" + owner + "; site=" + site
	if len(tag) > maxComment {
		tag = tag[:maxComment]
	}
	return tag
}

// ParseTag reads an ownership tag. ok is false when the comment is not one.
func ParseTag(comment string) (owner, site string, ok bool) {
	fields := map[string]string{}
	for part := range strings.SplitSeq(comment, ";") {
		k, v, found := strings.Cut(strings.TrimSpace(part), "=")
		if found {
			fields[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if fields["managed-by"] != ManagedBy {
		return "", "", false
	}
	return fields["owner"], fields["site"], true
}
