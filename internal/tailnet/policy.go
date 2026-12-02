package tailnet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// Policy is the part of a tailnet policy file regent checks.
type Policy struct {
	ACLs []struct {
		Action string   `json:"action"`
		Src    []string `json:"src"`
		Dst    []string `json:"dst"`
	} `json:"acls"`
	Grants []struct {
		Src []string `json:"src"`
		Dst []string `json:"dst"`
	} `json:"grants"`
	TagOwners map[string][]string `json:"tagOwners"`
}

// ErrNoPolicyAccess means the OAuth client can't read the policy file.
var ErrNoPolicyAccess = errors.New("the OAuth client can't read the policy file (scope policy_file:read)")

// Policy reads the tailnet policy file (as JSON).
func (a *API) Policy(ctx context.Context) (*Policy, error) {
	tok, err := a.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base()+"/api/v2/tailnet/-/acl", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	var p Policy
	if err := a.do(req, &p); err != nil {
		// Without the scope Tailscale answers 403, or 404 as if there were no file.
		if strings.Contains(err.Error(), " 403 ") || strings.Contains(err.Error(), " 401 ") || strings.Contains(err.Error(), " 404 ") {
			return nil, ErrNoPolicyAccess
		}
		return nil, err
	}
	return &p, nil
}

// Finding is one problem in the policy, for tag.
type Finding struct {
	What string // what is wrong
	Fix  string
}

// Audit checks that only people (not other devices, tags or the environments
// themselves) can reach devices with tag, and that tag reaches nothing. The rules
// regent recommends:
//
//	"tagOwners": { "tag:regent": ["autogroup:admin"] },
//	"grants":    [{ "src": ["you@example.com"], "dst": ["tag:regent"], "ip": ["tcp:443"] }]
func (p *Policy) Audit(tag string) []Finding {
	var out []Finding
	if _, ok := p.TagOwners[tag]; !ok {
		out = append(out, Finding{
			What: tag + " is not in tagOwners, so environments can't join the tailnet",
			Fix:  `add "tagOwners": { "` + tag + `": ["autogroup:admin"] } to the policy file`,
		})
	}
	type rule struct{ src, dst []string }
	var rules []rule
	for _, r := range p.ACLs {
		if r.Action == "" || r.Action == "accept" {
			dst := make([]string, len(r.Dst))
			for i, d := range r.Dst {
				dst[i] = aclHost(d)
			}
			rules = append(rules, rule{r.Src, dst})
		}
	}
	for _, g := range p.Grants {
		rules = append(rules, rule{g.Src, g.Dst})
	}
	if len(p.ACLs) == 0 && len(p.Grants) == 0 && p.TagOwners == nil {
		// An empty policy file means Tailscale's default: allow all.
		rules = append(rules, rule{[]string{"*"}, []string{"*"}})
	}

	// includes reports whether a rule's source or destination covers devices with tag:
	// autogroup:tagged is every tagged device, so it includes the environments too.
	includes := func(s string) bool { return s == "*" || s == tag || s == "autogroup:tagged" }
	allowAll, outbound := false, false
	risky := map[string]bool{}
	for _, r := range rules {
		toTag := slices.ContainsFunc(r.dst, includes)
		fromTag := slices.ContainsFunc(r.src, includes)
		if slices.Contains(r.src, "*") && slices.Contains(r.dst, "*") {
			allowAll = true
			continue
		}
		if toTag {
			for _, s := range r.src {
				if s == "*" || s == "autogroup:tagged" || strings.HasPrefix(s, "tag:") {
					risky[s] = true
				}
			}
		}
		if fromTag && slices.ContainsFunc(r.dst, func(d string) bool { return d != tag }) {
			outbound = true
		}
	}
	if allowAll {
		out = append(out, Finding{
			What: "the policy allows all traffic: every device in the tailnet can control every environment, and environments can reach everything",
			Fix:  "replace the allow-all rule with one that lets only you reach " + tag + " (see regent tailnet setup --help)",
		})
	}
	if len(risky) > 0 {
		var srcs []string
		for s := range risky {
			srcs = append(srcs, s)
		}
		sort.Strings(srcs)
		what := fmt.Sprintf("devices, not only people, can reach %s: %s", tag, strings.Join(srcs, ", "))
		if risky[tag] || risky["autogroup:tagged"] {
			what += " (one environment can control the others)"
		}
		out = append(out, Finding{What: what, Fix: "let only users (you@example.com, autogroup:admin) reach " + tag})
	}
	if outbound && !allowAll {
		out = append(out, Finding{
			What: tag + " can reach other devices in the tailnet; agents in an environment could use that",
			Fix:  "remove " + tag + " (and \"*\", autogroup:tagged) from rule sources that point anywhere else",
		})
	}
	return out
}

// aclHost is the host part of an ACL destination ("tag:regent:443" → "tag:regent",
// "*:*" → "*").
func aclHost(d string) string {
	if i := strings.LastIndex(d, ":"); i > 0 {
		host := d[:i]
		if host == "*" || strings.HasPrefix(host, "tag:") || strings.HasPrefix(host, "autogroup:") || strings.HasPrefix(host, "group:") || !strings.Contains(host, ":") {
			return host
		}
	}
	return d
}
