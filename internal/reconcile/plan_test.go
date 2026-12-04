package reconcile

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ferensz/technitium-sync/internal/technitium"
)

const owner = "nginx-ui"

func a(name, ip, comment string) technitium.Record {
	return technitium.Record{Name: name, Type: "A", TTL: 300, Comments: comment, RData: technitium.RData{IPAddress: ip}}
}

func aaaa(name, ip, comment string) technitium.Record {
	return technitium.Record{Name: name, Type: "AAAA", TTL: 300, Comments: comment, RData: technitium.RData{IPAddress: ip}}
}

func cname(name, target string) technitium.Record {
	return technitium.Record{Name: name, Type: "CNAME", TTL: 300, RData: technitium.RData{CNAME: target}}
}

func tag(site string) string { return Tag(owner, site) }

func desired(site, zone, ipv4, ipv6 string, names ...string) map[Key]DesiredRecord {
	d, _, _ := BuildDesired([]SiteNames{{Site: site, Names: names}}, []ZoneInfo{{Name: zone, Managed: true}}, ipv4, ipv6)
	return d
}

// changes renders the plan's changes as short strings for comparison.
func changes(p Plan) []string {
	var out []string
	for _, c := range p.Changes {
		s := fmt.Sprintf("%s %s %s", c.Kind, c.Type, c.Name)
		switch c.Kind {
		case ChangeAdd:
			s += " " + c.Value
		case ChangeUpdate:
			s += " " + c.OldValue + "->" + c.Value
		case ChangeDelete:
			s += " " + c.OldValue
		}
		out = append(out, s)
	}
	return out
}

func rowState(p Plan, name, typ string) string {
	for _, r := range p.Rows {
		if r.Name == name && r.Type == typ {
			return r.State
		}
	}
	return ""
}

func TestPlan(t *testing.T) {
	zone := "example.com"
	cases := []struct {
		name     string
		in       PlanInput
		want     []string
		state    map[string]string // "name/type" -> row state
		notState map[string]bool
	}{
		{
			name:  "new names are added",
			in:    PlanInput{Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com", "*.example.com")},
			want:  []string{"add A *.example.com 10.0.0.1", "add A www.example.com 10.0.0.1"},
			state: map[string]string{"www.example.com/A": StatePending},
		},
		{
			name: "in sync is a no-op",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {a("www.example.com", "10.0.0.1", tag("site1"))}},
			},
			want:  nil,
			state: map[string]string{"www.example.com/A": StateInSync},
		},
		{
			name: "target change updates",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.2", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {a("www.example.com", "10.0.0.1", tag("site1"))}},
			},
			want: []string{"update A www.example.com 10.0.0.1->10.0.0.2"},
		},
		{
			name: "comment or ttl drift is refreshed",
			in: PlanInput{
				Desired: desired("site2", zone, "10.0.0.1", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {a("www.example.com", "10.0.0.1", tag("site1"))}},
			},
			want: []string{"update A www.example.com 10.0.0.1->10.0.0.1"},
		},
		{
			name: "duplicate owned records are collapsed",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {
					a("www.example.com", "10.0.0.9", tag("site1")),
					a("www.example.com", "10.0.0.1", tag("site1")),
				}},
			},
			want: []string{"delete A www.example.com 10.0.0.9"},
		},
		{
			name: "ipv6 adds AAAA, clearing it deletes AAAA",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {
					a("www.example.com", "10.0.0.1", tag("site1")),
					aaaa("www.example.com", "2001:db8::1", tag("site1")),
				}},
			},
			want:  []string{"delete AAAA www.example.com 2001:db8::1"},
			state: map[string]string{"www.example.com/AAAA": StatePending},
		},
		{
			name: "disabled or deleted site removes its records",
			in: PlanInput{
				Desired: map[Key]DesiredRecord{},
				Records: map[string][]technitium.Record{zone: {
					a("old.example.com", "10.0.0.1", tag("gone")),
					a("manual.example.com", "10.0.0.5", "hand made"),
				}},
			},
			want: []string{"delete A old.example.com 10.0.0.1"},
		},
		{
			name: "records of another owner are not ours",
			in: PlanInput{
				Desired: map[Key]DesiredRecord{},
				Records: map[string][]technitium.Record{zone: {a("x.example.com", "10.0.0.1", Tag("other-instance", "s"))}},
			},
			want: nil,
		},
		{
			name: "unmanaged record conflicts with skip policy",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {a("www.example.com", "192.0.2.1", "")}},
			},
			want:  nil,
			state: map[string]string{"www.example.com/A": StateConflict},
		},
		{
			name: "unmanaged CNAME conflicts too",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {cname("www.example.com", "elsewhere.example.net")}},
			},
			want:  nil,
			state: map[string]string{"www.example.com/A": StateConflict},
		},
		{
			name: "global takeover replaces unmanaged records",
			in: PlanInput{
				Desired:     desired("site1", zone, "10.0.0.1", "", "www.example.com", "alias.example.com"),
				TakeoverAll: true,
				Records: map[string][]technitium.Record{zone: {
					a("www.example.com", "192.0.2.1", ""),
					cname("alias.example.com", "elsewhere.example.net"),
				}},
			},
			want: []string{
				"delete CNAME alias.example.com elsewhere.example.net",
				"add A alias.example.com 10.0.0.1",
				"add A www.example.com 10.0.0.1",
				"delete A www.example.com 192.0.2.1",
			},
		},
		{
			name: "per-record takeover only touches that key",
			in: PlanInput{
				Desired:  desired("site1", zone, "10.0.0.1", "", "a.example.com", "b.example.com"),
				Takeover: map[Key]bool{{"a.example.com", "A"}: true},
				Records: map[string][]technitium.Record{zone: {
					a("a.example.com", "192.0.2.1", ""),
					a("b.example.com", "192.0.2.2", ""),
				}},
			},
			want:  []string{"add A a.example.com 10.0.0.1", "delete A a.example.com 192.0.2.1"},
			state: map[string]string{"b.example.com/A": StateConflict},
		},
		{
			name: "same-address unmanaged record still conflicts with skip policy",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				Records: map[string][]technitium.Record{zone: {a("www.example.com", "10.0.0.1", "")}},
			},
			want:  nil,
			state: map[string]string{"www.example.com/A": StateConflict},
		},
		{
			name: "takeover adopts a same-address unmanaged record in place",
			in: PlanInput{
				Desired:  desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				Takeover: map[Key]bool{{"www.example.com", "A"}: true},
				Records:  map[string][]technitium.Record{zone: {a("www.example.com", "10.0.0.1", "manual")}},
			},
			want:  []string{"update A www.example.com 10.0.0.1->10.0.0.1"},
			state: map[string]string{"www.example.com/A": StatePending},
		},
		{
			name: "takeover keeps the matching record and removes the others",
			in: PlanInput{
				Desired:     desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				TakeoverAll: true,
				Records: map[string][]technitium.Record{zone: {
					a("www.example.com", "192.0.2.1", ""),
					a("www.example.com", "10.0.0.1", ""),
				}},
			},
			want: []string{"update A www.example.com 10.0.0.1->10.0.0.1", "delete A www.example.com 192.0.2.1"},
		},
		{
			name: "mixed record set is protected under skip",
			in: PlanInput{
				Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				TTL:     600,
				Records: map[string][]technitium.Record{zone: {
					a("www.example.com", "10.0.0.1", tag("site1")),
					a("www.example.com", "192.0.2.1", "manual"),
				}},
			},
			state: map[string]string{"www.example.com/A": StateConflict},
		},
		{
			name: "ignored keys are left alone",
			in: PlanInput{
				Desired:     desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				TakeoverAll: true,
				Ignored:     map[Key]bool{{"www.example.com", "A"}: true, {"old.example.com", "A"}: true},
				Records: map[string][]technitium.Record{zone: {
					a("www.example.com", "192.0.2.1", ""),
					a("old.example.com", "10.0.0.1", tag("gone")),
				}},
			},
			want:  nil,
			state: map[string]string{"www.example.com/A": StateIgnored, "old.example.com/A": StateIgnored},
		},
		{
			name: "records of unreadable sites are kept",
			in: PlanInput{
				Desired:   map[Key]DesiredRecord{},
				KeepSites: map[string]bool{"broken": true},
				Records:   map[string][]technitium.Record{zone: {a("b.example.com", "10.0.0.1", tag("broken"))}},
			},
			want:  nil,
			state: map[string]string{"b.example.com/A": StateKept},
		},
		{
			name: "unreadable zone plans nothing",
			in: PlanInput{
				Desired:         desired("site1", zone, "10.0.0.1", "", "www.example.com"),
				UnreadableZones: map[string]bool{zone: true},
			},
			want:  nil,
			state: map[string]string{"www.example.com/A": StateError},
		},
		{
			name: "records left in a no longer managed zone are cleaned up",
			in: PlanInput{
				Desired: map[Key]DesiredRecord{},
				Records: map[string][]technitium.Record{"old.lan": {a("x.old.lan", "10.0.0.1", tag("s"))}},
			},
			want: []string{"delete A x.old.lan 10.0.0.1"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.in.OwnerID = owner
			c.in.TTL = 300
			p := BuildPlan(c.in)
			if got := changes(p); !reflect.DeepEqual(got, c.want) {
				t.Errorf("changes:\n got  %q\n want %q", got, c.want)
			}
			for k, want := range c.state {
				name, typ, _ := strings.Cut(k, "/")
				if got := rowState(p, name, typ); got != want {
					t.Errorf("row %s state = %q, want %q", k, got, want)
				}
			}
			for _, ch := range p.Changes {
				if ch.Kind != ChangeDelete && ch.comments == "" {
					t.Errorf("%s change without ownership comment", ch.Kind)
				}
			}
		})
	}
}

func TestBuildDesired(t *testing.T) {
	zones := []ZoneInfo{
		{Name: "example.com", Managed: true},
		{Name: "lab.example.com", Managed: false, Reason: ""},
		{Name: "sec.example.org", Managed: false, Reason: "Secondary zones cannot be written"},
	}
	sites := []SiteNames{
		{Site: "b-site", Names: []string{"www.example.com", "b.example.com"}},
		{Site: "a-site", Names: []string{"www.example.com", "*.example.com", "x.lab.example.com", "y.sec.example.org", "z.other.net"}},
	}
	d, out, issues := BuildDesired(sites, zones, "10.0.0.1", "2001:db8::1")

	if got := d[Key{"www.example.com", "A"}].Site; got != "a-site" {
		t.Errorf("www owner = %q, want a-site (first by name)", got)
	}
	if _, ok := d[Key{"*.example.com", "AAAA"}]; !ok {
		t.Errorf("wildcard AAAA missing")
	}
	if len(d) != 6 { // www, *, b × A/AAAA
		t.Errorf("desired = %d records, want 6", len(d))
	}
	if len(issues) != 1 || issues[0].Kind != IssueDuplicate || issues[0].Site != "b-site" {
		t.Errorf("issues = %+v", issues)
	}
	msgs := map[string]string{}
	for _, r := range out {
		msgs[r.Name] = r.Message
	}
	if !strings.Contains(msgs["x.lab.example.com"], "lab.example.com is not managed") {
		t.Errorf("nested unmanaged zone message = %q", msgs["x.lab.example.com"])
	}
	if !strings.Contains(msgs["y.sec.example.org"], "cannot be written") {
		t.Errorf("secondary zone message = %q", msgs["y.sec.example.org"])
	}
	if !strings.Contains(msgs["z.other.net"], "no Technitium zone") {
		t.Errorf("uncovered name message = %q", msgs["z.other.net"])
	}
}

func TestClosestZone(t *testing.T) {
	zones := []string{"example.com", "sub.example.com", "le.com", ""}
	cases := map[string]string{
		"example.com":          "example.com",
		"www.example.com":      "example.com",
		"a.sub.example.com":    "sub.example.com",
		"*.sub.example.com":    "sub.example.com",
		"notexample.com":       "",
		"www.example.com.evil": "",
	}
	for name, want := range cases {
		if got := ClosestZone(name, zones); got != want {
			t.Errorf("ClosestZone(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestTag(t *testing.T) {
	tg := Tag("edge-1", "my;site")
	o, s, ok := ParseTag(tg)
	if !ok || o != "edge-1" || s != "my_site" {
		t.Errorf("round trip = %q %q %v", o, s, ok)
	}
	if _, _, ok := ParseTag("hand made"); ok {
		t.Error("plain comment parsed as tag")
	}
	if long := Tag("o", strings.Repeat("s", 400)); len(long) > 255 {
		t.Errorf("tag length %d > 255", len(long))
	}
	if strings.HasPrefix(tg, "{") {
		t.Error("tag must not start with {")
	}
}

func TestPlanSameAddressMessages(t *testing.T) {
	const zone = "example.com"
	in := PlanInput{
		Desired: desired("site1", zone, "10.0.0.1", "", "www.example.com"),
		Records: map[string][]technitium.Record{zone: {a("www.example.com", "10.0.0.1", "")}},
		OwnerID: owner,
	}
	p := BuildPlan(in)
	if msg := p.Rows[0].Message; !strings.Contains(msg, "same address") {
		t.Errorf("conflict message = %q", msg)
	}
	if p.Rows[0].TakeoverRequested {
		t.Error("conflict row marked as takeover requested")
	}

	in.Takeover = map[Key]bool{{"www.example.com", "A"}: true}
	p = BuildPlan(in)
	if !p.Rows[0].TakeoverRequested || p.Rows[0].Message != "adopts the existing record" {
		t.Errorf("takeover row = %+v", p.Rows[0])
	}
	if c := p.Changes[0]; c.comments != Tag(owner, "site1") || !strings.HasPrefix(c.Reason, "take over") {
		t.Errorf("adopt change = %+v", c)
	}
}

func TestPlanLeavesUnrestorableCNAMEAlone(t *testing.T) {
	const zone = "example.com"
	alias := cname("alias.example.com", "target.example.net")
	alias.ExpiryTTL = 120
	p := BuildPlan(PlanInput{
		Desired:     desired("site1", zone, "10.0.0.1", "2001:db8::1", alias.Name),
		Records:     map[string][]technitium.Record{zone: {alias}},
		TakeoverAll: true,
	})
	if len(p.Changes) != 0 || len(p.Rows) != 2 {
		t.Fatalf("expiring alias was not protected: %+v", p)
	}
	for _, row := range p.Rows {
		if row.State != StateConflict || !row.TakeoverBlocked {
			t.Errorf("row should show takeovers are unavailable: %+v", row)
		}
	}
}
