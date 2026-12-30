package accesshistory

import (
	"cmp"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	defaultLimit = 50
	// MaxLimit bounds a single response, including a page prefix fetched by
	// a master merging results from several nodes.
	MaxLimit = 2000
	maxPage  = 1_000_000 // page * MaxLimit fits even on 32-bit builds
)

// Filter selects records by exact labels, a domain substring and inclusive
// Unix-second bounds. An empty label or zero time leaves that filter open.
type Filter struct {
	User, Node, Domain, Outbound string
	From, To                     int64
	Page, Limit                  int
	ProbeHost                    string // Empty unless the request opts into hiding likely health checks.
}

// Parse validates a request without including user-supplied values in errors.
func Parse(q url.Values) (Filter, error) {
	f := Filter{
		User: q.Get("user"), Node: q.Get("node"), Domain: q.Get("domain"), Outbound: q.Get("outbound"),
		Page: 1, Limit: defaultLimit,
	}
	for _, v := range []string{f.User, f.Node, f.Domain, f.Outbound} {
		if len(v) > 512 {
			return Filter{}, errors.New("access filter too long")
		}
	}
	switch q.Get("hideHealthChecks") {
	case "", "0":
	case "1":
		host := q.Get("probeHost")
		if host == "" {
			host = "www.gstatic.com"
		}
		if !validProbeHost(host) {
			return Filter{}, errors.New("invalid probeHost")
		}
		f.ProbeHost = strings.ToLower(host)
	default:
		return Filter{}, errors.New("invalid hideHealthChecks")
	}
	var err error
	if v := q.Get("page"); v != "" {
		if f.Page, err = strconv.Atoi(v); err != nil || f.Page < 1 || f.Page > maxPage {
			return Filter{}, errors.New("invalid page")
		}
	}
	if v := q.Get("limit"); v != "" {
		if f.Limit, err = strconv.Atoi(v); err != nil || f.Limit < 1 || f.Limit > MaxLimit {
			return Filter{}, errors.New("invalid limit")
		}
	}
	if v := q.Get("from"); v != "" {
		if f.From, err = strconv.ParseInt(v, 10, 64); err != nil || f.From < 0 {
			return Filter{}, errors.New("invalid from")
		}
	}
	if v := q.Get("to"); v != "" {
		if f.To, err = strconv.ParseInt(v, 10, 64); err != nil || f.To < 0 {
			return Filter{}, errors.New("invalid to")
		}
	}
	if f.To != 0 && f.From > f.To {
		return Filter{}, errors.New("invalid time range")
	}
	return f, nil
}

// Result includes filters available across all retained rows, independent of
// the current page. MaxPage is set only when a cluster merge bounds navigation.
type Result struct {
	Disabled           bool     `json:"disabled,omitempty"`
	Items              []Record `json:"items"`
	Total              int      `json:"total"`
	Page               int      `json:"page"`
	Limit              int      `json:"limit"`
	Users              []string `json:"users"`
	Nodes              []string `json:"nodes"`
	Outbounds          []string `json:"outbounds"`
	Unavailable        []string `json:"unavailable"`
	Oldest             int64    `json:"oldest"`
	Truncated          bool     `json:"truncated"`
	HiddenHealthChecks int      `json:"hiddenHealthChecks"`
	MaxPage            int      `json:"maxPage,omitempty"`
}

func (f Filter) matches(r *Record) bool {
	if f.User != "" && f.User != r.User || f.Node != "" && f.Node != r.Node {
		return false
	}
	if r.Time < f.From || f.To != 0 && r.Time > f.To {
		return false
	}
	if f.Outbound == "@unknown" {
		if r.Outbound != "" {
			return false
		}
	} else if f.Outbound != "" && f.Outbound != r.Outbound {
		return false
	}
	return f.Domain == "" || strings.Contains(strings.ToLower(r.Domain), f.Domain)
}

type labels map[string]struct{}

func (m labels) sorted() []string {
	out := make([]string, 0, len(m))
	for s := range m {
		if s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// Query returns the requested page, newest first. Ties keep reverse insertion
// order, so equal timestamps cannot shuffle records between pages.
func (h *History) Query(f Filter) Result {
	if f.Limit <= 0 {
		f.Limit = defaultLimit
	}
	f.Limit = min(f.Limit, MaxLimit)
	f.Page = min(max(f.Page, 1), maxPage)
	f.Domain = strings.ToLower(f.Domain)
	rows, cutoff, dropped := h.snapshot()
	slices.Reverse(rows)
	// Native events normally arrive in order. A clock adjustment or two
	// concurrent producers can still deliver an older event after a newer one.
	newest := func(a, b *Record) int { return cmp.Compare(b.Time, a.Time) }
	if !slices.IsSortedFunc(rows, newest) {
		slices.SortStableFunc(rows, newest)
	}
	result := Result{
		Page: f.Page, Limit: f.Limit, Truncated: dropped,
		Items: make([]Record, 0, min(f.Limit, len(rows))), Unavailable: []string{},
	}
	users, nodes, outbounds := labels{}, labels{}, labels{}
	var probes probeIndex
	if f.ProbeHost != "" {
		probes = make(probeIndex)
		for _, r := range rows {
			if r.Time > cutoff && probeCandidate(r, f.ProbeHost) && f.matches(r) {
				probes.add(r)
			}
		}
	}
	offset := (f.Page - 1) * f.Limit
	for _, r := range rows {
		if r.Time <= cutoff {
			break
		}
		result.Oldest = r.Time
		users[r.User], nodes[r.Node], outbounds[r.Outbound] = struct{}{}, struct{}{}, struct{}{}
		if f.matches(r) {
			if probes != nil && probes.hides(r, f.ProbeHost) {
				result.HiddenHealthChecks++
				continue
			}
			if result.Total >= offset && len(result.Items) < f.Limit {
				result.Items = append(result.Items, *r)
			}
			result.Total++
		}
	}
	result.Users, result.Nodes, result.Outbounds = users.sorted(), nodes.sorted(), outbounds.sorted()
	return result
}
