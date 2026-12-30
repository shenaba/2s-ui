package accesshistory

import (
	"regexp"
	"slices"
	"strings"
)

// Accept a single ASCII DNS name, never an IP prefix, wildcard or URL.
var probeLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validProbeHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !probeLabel.MatchString(label) {
			return false
		}
	}
	last := host[strings.LastIndexByte(host, '.')+1:]
	return strings.ContainsAny(last, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

type probeKey struct {
	user string
	time int64
}

// Each second holds the only inbound seen, or "" if there were several.
// Checking three buckets per row avoids pairwise scans during a burst.
type probeIndex map[probeKey]string

func probeCandidate(r *Record, host string) bool {
	return r.Network == "tcp" && r.User != "" && r.Inbound != "" && strings.EqualFold(r.Domain, host)
}

func (p probeIndex) add(r *Record) {
	key := probeKey{r.User, r.Time}
	if old, ok := p[key]; ok && old != r.Inbound {
		p[key] = ""
	} else {
		p[key] = r.Inbound
	}
}

func (p probeIndex) hides(r *Record, host string) bool {
	if !probeCandidate(r, host) {
		return false
	}
	for delta := int64(-1); delta <= 1; delta++ {
		if tag, ok := p[probeKey{r.User, r.Time + delta}]; ok && tag != r.Inbound {
			return true
		}
	}
	return false
}

// FilterMergedProbes classifies the bounded cluster window before paging.
// Counts cover only inspected rows, since peers may have unseen older matches.
func (r *Result) FilterMergedProbes(host string) {
	probes := make(probeIndex)
	for i := range r.Items {
		if probeCandidate(&r.Items[i], host) {
			probes.add(&r.Items[i])
		}
	}
	n := len(r.Items)
	r.Truncated = r.Truncated || r.Total > n
	r.Items = slices.DeleteFunc(r.Items, func(row Record) bool { return probes.hides(&row, host) })
	r.Total = len(r.Items)
	r.HiddenHealthChecks = n - r.Total
}
