// Package servernames extracts the DNS names an nginx site answers for from
// its configuration file.
//
// The file is parsed with gonginx, the parser nginx-ui itself uses, so any
// file nginx-ui saves parses here too. Every server_name of every server
// block is normalised into zero, one or two DNS owner names:
//
//	www.example.com    -> www.example.com
//	*.example.com      -> *.example.com            (wildcard record)
//	.example.com       -> example.com, *.example.com
//	example.*, ~regex, _, "", localhost, $var, IPs, names without a dot -> skipped
package servernames

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/tufanbarisyildirim/gonginx/config"
	"github.com/tufanbarisyildirim/gonginx/parser"
	"golang.org/x/net/idna"
)

// Skipped is a server_name value that does not map to a DNS record.
type Skipped struct {
	Value  string
	Reason string
}

// Result is what Extract found in one file.
type Result struct {
	// Names are the normalised DNS names, sorted and unique.
	Names []string
	// Skipped lists the values that were left out and why.
	Skipped []Skipped
}

// Extract parses an nginx configuration file and returns the DNS names of
// its server blocks.
func Extract(content string) (Result, error) {
	p := parser.NewStringParser(content, parser.WithSkipValidDirectivesErr())
	conf, err := p.Parse()
	if err != nil {
		return Result{}, fmt.Errorf("parse nginx config: %w", err)
	}

	seen := map[string]bool{}
	var res Result
	for _, d := range conf.FindDirectives("server_name") {
		if _, ok := d.GetParent().(*config.Server); !ok {
			continue
		}
		for _, prm := range d.GetParameters() {
			names, reason := Normalize(prm.Value)
			if reason != "" {
				res.Skipped = append(res.Skipped, Skipped{Value: prm.Value, Reason: reason})
				continue
			}
			for _, n := range names {
				if !seen[n] {
					seen[n] = true
					res.Names = append(res.Names, n)
				}
			}
		}
	}
	slices.Sort(res.Names)
	return res, nil
}

var profile = idna.New(
	idna.MapForLookup(),
	idna.Transitional(false),
	idna.BidiRule(),
	// Underscores show up in real host names; let Technitium decide.
	idna.StrictDomainName(false),
)

// Normalize turns one server_name value into DNS names. A non-empty reason
// means the value was skipped.
func Normalize(raw string) ([]string, string) {
	v := strings.TrimSpace(raw)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	}
	v = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(v)), ".")

	switch {
	case v == "":
		return nil, "empty name"
	case v == "_":
		return nil, "catch-all name"
	case strings.HasPrefix(v, "~"):
		return nil, "regular expression"
	case strings.Contains(v, "$"):
		return nil, "variable"
	}

	both := false
	wildcard := false
	switch {
	case strings.HasPrefix(v, "."):
		both = true
		v = v[1:]
	case strings.HasPrefix(v, "*."):
		wildcard = true
		v = v[2:]
	}
	if strings.Contains(v, "*") {
		return nil, "wildcard not in the first label"
	}
	if v == "localhost" || strings.HasSuffix(v, ".localhost") {
		return nil, "localhost"
	}
	if _, err := netip.ParseAddr(strings.Trim(v, "[]")); err == nil {
		return nil, "IP address"
	}
	if !strings.Contains(v, ".") {
		return nil, "not a fully qualified name"
	}

	ascii, err := profile.ToASCII(v)
	if err != nil || ascii == "" || strings.Contains(ascii, "..") {
		return nil, "invalid domain name"
	}

	switch {
	case both:
		return []string{ascii, "*." + ascii}, ""
	case wildcard:
		return []string{"*." + ascii}, ""
	default:
		return []string{ascii}, ""
	}
}
