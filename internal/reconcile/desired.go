package reconcile

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// SiteNames is the list of DNS names one enabled site answers for.
type SiteNames struct {
	Site  string
	Names []string
}

// ZoneInfo describes one Technitium zone for scope decisions.
type ZoneInfo struct {
	Name string
	// Managed is true for a configured zone that exists and is writable.
	Managed bool
	// Reason explains why a configured zone is not managed.
	Reason string
}

// DesiredRecord is a record an enabled site needs.
type DesiredRecord struct {
	Key
	Zone  string
	Site  string
	Value string
}

// ClosestZone returns the longest zone name that is name itself or one of
// its parents, or "" when no zone covers name.
func ClosestZone(name string, zones []string) string {
	best := ""
	for _, z := range zones {
		if z == "" {
			continue
		}
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(best) {
			best = z
		}
	}
	return best
}

// BuildDesired maps the site names onto zones and target addresses. Names
// outside the managed zones become out_of_scope rows; a name claimed by two
// sites goes to the first site by name and is reported.
func BuildDesired(sites []SiteNames, zones []ZoneInfo, ipv4, ipv6 string) (map[Key]DesiredRecord, []Row, []Issue) {
	names := make([]string, 0, len(zones))
	byName := make(map[string]ZoneInfo, len(zones))
	for _, z := range zones {
		names = append(names, z.Name)
		byName[z.Name] = z
	}

	sorted := slices.Clone(sites)
	slices.SortFunc(sorted, func(a, b SiteNames) int { return cmp.Compare(a.Site, b.Site) })

	desired := map[Key]DesiredRecord{}
	owner := map[string]string{} // name -> site
	var outOfScope []Row
	var issues []Issue
	reported := map[string]bool{}
	outSeen := map[string]bool{}

	for _, s := range sorted {
		for _, name := range s.Names {
			if first, taken := owner[name]; taken {
				if first != s.Site && !reported[name+"\x00"+s.Site] {
					reported[name+"\x00"+s.Site] = true
					issues = append(issues, Issue{
						Kind:     IssueDuplicate,
						Severity: SeverityWarning,
						Site:     s.Site,
						Name:     name,
						Message:  fmt.Sprintf("%s is also served by site %s; the record follows %s", name, first, first),
					})
				}
				continue
			}

			if outSeen[name] {
				continue
			}
			zone := ClosestZone(name, names)
			if zone == "" {
				outSeen[name] = true
				outOfScope = append(outOfScope, Row{Name: name, Site: s.Site, State: StateOutOfScope, Message: "no Technitium zone covers this name"})
				continue
			}
			info := byName[zone]
			if !info.Managed {
				outSeen[name] = true
				msg := fmt.Sprintf("zone %s is not managed", zone)
				if info.Reason != "" {
					msg = fmt.Sprintf("zone %s: %s", zone, info.Reason)
				}
				outOfScope = append(outOfScope, Row{Name: name, Zone: zone, Site: s.Site, State: StateOutOfScope, Message: msg})
				continue
			}

			owner[name] = s.Site
			desired[Key{name, "A"}] = DesiredRecord{Key: Key{name, "A"}, Zone: zone, Site: s.Site, Value: ipv4}
			if ipv6 != "" {
				desired[Key{name, "AAAA"}] = DesiredRecord{Key: Key{name, "AAAA"}, Zone: zone, Site: s.Site, Value: ipv6}
			}
		}
	}
	return desired, outOfScope, issues
}
