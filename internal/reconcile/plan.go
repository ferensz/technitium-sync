package reconcile

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/ferensz/technitium-sync/internal/technitium"
)

// PlanInput is everything BuildPlan needs. It holds no I/O handles, so the
// planner is a pure function.
type PlanInput struct {
	Desired map[Key]DesiredRecord
	// Records holds the records of every zone that was read, by zone name.
	Records map[string][]technitium.Record
	// UnreadableZones are managed zones whose records could not be listed;
	// nothing is planned for them.
	UnreadableZones map[string]bool
	OwnerID         string
	TTL             int
	// TakeoverAll is the global takeover conflict policy.
	TakeoverAll bool
	// Takeover holds one-shot takeovers requested from the UI.
	Takeover map[Key]bool
	// Ignored keys are never written and never reported as conflicts.
	Ignored map[Key]bool
	// KeepSites are sites whose configuration could not be read: their
	// records are kept instead of deleted.
	KeepSites map[string]bool
}

// Plan is the outcome of BuildPlan.
type Plan struct {
	Rows    []Row
	Changes []Change
}

type entry struct {
	zone  string
	rec   technitium.Record
	owned bool
	site  string
	used  bool
}

// BuildPlan compares the desired records with what Technitium holds and
// returns the rows for the UI and the changes to apply, in order.
func BuildPlan(in PlanInput) Plan {
	// Index the A, AAAA and CNAME records of every zone by owner name.
	byName := map[string][]*entry{}
	zones := make([]string, 0, len(in.Records))
	for z := range in.Records {
		zones = append(zones, z)
	}
	slices.Sort(zones)
	for _, z := range zones {
		for _, r := range in.Records[z] {
			if r.Type != "A" && r.Type != "AAAA" && r.Type != "CNAME" {
				continue
			}
			e := &entry{zone: z, rec: r}
			if r.Type != "CNAME" {
				if owner, site, ok := ParseTag(r.Comments); ok && owner == in.OwnerID {
					e.owned, e.site = true, site
				}
			}
			byName[r.Name] = append(byName[r.Name], e)
		}
	}

	keys := make([]Key, 0, len(in.Desired))
	for k := range in.Desired {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareKeys)

	var p Plan
	cnameDeletes := map[*entry]bool{}
	for _, k := range keys {
		planDesired(&p, in, in.Desired[k], byName[k.Name], cnameDeletes)
	}
	planOrphans(&p, in, byName)
	return p
}

func compareKeys(a, b Key) int {
	if c := cmp.Compare(a.Name, b.Name); c != 0 {
		return c
	}
	return cmp.Compare(a.Type, b.Type)
}

func (p *Plan) addRow(r Row) int {
	p.Rows = append(p.Rows, r)
	return len(p.Rows) - 1
}

func (p *Plan) addChange(row int, c Change) {
	c.row = row
	c.Status = ChangePlanned
	p.Changes = append(p.Changes, c)
	p.Rows[row].State = StatePending
}

func describe(e *entry) string {
	if e.rec.Type == "CNAME" {
		return "CNAME " + e.rec.Value()
	}
	if e.owned {
		return e.rec.Value()
	}
	return e.rec.Value() + " (unmanaged)"
}

func planDesired(p *Plan, in PlanInput, d DesiredRecord, atName []*entry, cnameDeletes map[*entry]bool) {
	row := Row{Name: d.Name, Type: d.Type, Zone: d.Zone, Site: d.Site, Desired: d.Value, State: StateInSync, TakeoverRequested: in.Takeover[d.Key]}

	var owned, conflicts []*entry
	for _, e := range atName {
		if e.zone != d.Zone {
			continue
		}
		switch {
		case e.rec.Type == d.Type && e.owned:
			owned = append(owned, e)
			row.Actual = append(row.Actual, describe(e))
		case e.rec.Type == d.Type || e.rec.Type == "CNAME":
			conflicts = append(conflicts, e)
			row.Actual = append(row.Actual, describe(e))
		}
	}

	if in.UnreadableZones[d.Zone] {
		row.State = StateError
		row.Message = "the zone could not be read"
		p.addRow(row)
		return
	}

	if in.Ignored[d.Key] {
		for _, e := range owned {
			e.used = true
		}
		row.State = StateIgnored
		row.Message = "ignored, the plugin leaves this name alone"
		p.addRow(row)
		return
	}

	comment := Tag(in.OwnerID, d.Site)
	group := d.Zone + "/" + d.Key.String()
	for _, e := range owned {
		e.used = true
	}

	if len(owned) > 0 && len(conflicts) == 0 {
		idx := p.addRow(row)

		keep := slices.IndexFunc(owned, func(e *entry) bool { return e.rec.Value() == d.Value })
		if keep >= 0 {
			e := owned[keep]
			if e.rec.TTL != in.TTL || e.rec.Comments != comment || e.rec.Disabled {
				p.addChange(idx, Change{Kind: ChangeUpdate, Zone: d.Zone, Name: d.Name, Type: d.Type, OldValue: d.Value, Value: d.Value,
					TTL: in.TTL, Site: d.Site, Reason: "refresh ttl, comment or enabled state", comments: comment, group: group})
			}
		} else {
			keep = 0
			p.addChange(idx, Change{Kind: ChangeUpdate, Zone: d.Zone, Name: d.Name, Type: d.Type, OldValue: owned[0].rec.Value(), Value: d.Value,
				TTL: in.TTL, Site: d.Site, Reason: "target address changed", comments: comment, group: group})
		}
		for i, e := range owned {
			if i == keep {
				continue
			}
			p.addChange(idx, Change{Kind: ChangeDelete, Zone: d.Zone, Name: d.Name, Type: d.Type, OldValue: e.rec.Value(),
				Site: d.Site, Reason: "duplicate managed record", group: group})
		}
		return
	}

	alias := slices.IndexFunc(conflicts, func(e *entry) bool { return e.rec.Type == "CNAME" })
	if alias >= 0 {
		e := conflicts[alias]
		if e.rec.Disabled || e.rec.ExpiryTTL != 0 || e.rec.Value() == "" {
			row.State = StateConflict
			row.TakeoverBlocked = true
			row.Message = "this CNAME cannot be taken over safely; replace it in Technitium"
			p.addRow(row)
			return
		}
		group = d.Zone + "/" + d.Name + "/CNAME"
	}

	if len(conflicts) > 0 && !in.TakeoverAll && !in.Takeover[d.Key] {
		row.State = StateConflict
		row.Message = "an unmanaged record already exists"
		if slices.ContainsFunc(conflicts, func(e *entry) bool { return e.rec.Type == d.Type && e.rec.Value() == d.Value }) {
			row.Message = "an unmanaged record with the same address already exists; take over to adopt it"
		}
		p.addRow(row)
		return
	}

	if len(conflicts) == 0 {
		idx := p.addRow(row)
		p.addChange(idx, Change{Kind: ChangeAdd, Zone: d.Zone, Name: d.Name, Type: d.Type, Value: d.Value,
			TTL: in.TTL, Site: d.Site, Reason: "new name", comments: comment, group: group})
		return
	}

	idx := p.addRow(row)
	p.Rows[idx].Message = "takes over the unmanaged record"
	if alias >= 0 {
		e := conflicts[alias]
		if !cnameDeletes[e] {
			cnameDeletes[e] = true
			p.addChange(idx, Change{Kind: ChangeDelete, Zone: d.Zone, Name: d.Name, Type: "CNAME", OldValue: e.rec.Value(),
				Site: d.Site, Reason: "take over: remove CNAME before adding address records", group: group, cname: &e.rec})
		}
	}

	candidates := append(slices.Clone(owned), conflicts...)
	keep := slices.IndexFunc(candidates, func(e *entry) bool { return e.rec.Type == d.Type && e.rec.Value() == d.Value })
	if keep < 0 {
		p.addChange(idx, Change{Kind: ChangeAdd, Zone: d.Zone, Name: d.Name, Type: d.Type, Value: d.Value,
			TTL: in.TTL, Site: d.Site, Reason: "take over unmanaged record", comments: comment, group: group})
	} else {
		e := candidates[keep]
		if !e.owned {
			p.Rows[idx].Message = "adopts the existing record"
		}
		if !e.owned || e.rec.TTL != in.TTL || e.rec.Comments != comment || e.rec.Disabled {
			p.addChange(idx, Change{Kind: ChangeUpdate, Zone: d.Zone, Name: d.Name, Type: d.Type, OldValue: d.Value, Value: d.Value,
				TTL: in.TTL, Site: d.Site, Reason: "take over: refresh matching address", comments: comment, group: group})
		}
	}
	for i, e := range candidates {
		if i == keep || e.rec.Type == "CNAME" {
			continue
		}
		p.addChange(idx, Change{Kind: ChangeDelete, Zone: d.Zone, Name: d.Name, Type: e.rec.Type, OldValue: e.rec.Value(),
			Site: d.Site, Reason: "take over: remove superseded address", group: group})
	}
}

func planOrphans(p *Plan, in PlanInput, byName map[string][]*entry) {
	var orphans []*entry
	for _, list := range byName {
		for _, e := range list {
			if e.owned && !e.used {
				orphans = append(orphans, e)
			}
		}
	}
	slices.SortFunc(orphans, func(a, b *entry) int {
		if c := compareKeys(Key{a.rec.Name, a.rec.Type}, Key{b.rec.Name, b.rec.Type}); c != 0 {
			return c
		}
		return cmp.Compare(a.rec.Value(), b.rec.Value())
	})

	for _, e := range orphans {
		k := Key{e.rec.Name, e.rec.Type}
		row := Row{Name: e.rec.Name, Type: e.rec.Type, Zone: e.zone, Site: e.site, Actual: []string{e.rec.Value()}, State: StateInSync}
		switch {
		case in.Ignored[k]:
			row.State = StateIgnored
			row.Message = "ignored, the plugin leaves this name alone"
			p.addRow(row)
		case in.KeepSites[e.site]:
			row.State = StateKept
			row.Message = fmt.Sprintf("kept because the configuration of site %s could not be read", e.site)
			p.addRow(row)
		default:
			idx := p.addRow(row)
			p.addChange(idx, Change{Kind: ChangeDelete, Zone: e.zone, Name: e.rec.Name, Type: e.rec.Type, OldValue: e.rec.Value(),
				Site: e.site, Reason: "no enabled site needs this record", group: e.zone + "/" + k.String()})
		}
	}
}
