package service

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/internal/accesshistory"
)

const accessDiskKey = "accessHistoryDisk"
const accessHistoryKey = "accessHistory"
const accessRecordCapacity = 50_000

var (
	localHistory    = accesshistory.New(accessRecordCapacity)
	historyPolicyMu sync.Mutex
)

// Read and publish under one lock so a slow stats tick cannot undo a settings
// change. The startup purge calls this before the first inbound can accept.
func refreshAccessHistory() (int, bool, error) {
	historyPolicyMu.Lock()
	defer historyPolicyMu.Unlock()
	// Read all three switches in one snapshot. A transient database error
	// pauses collection without turning it into a request to delete the file.
	var rows []model.Setting
	err := database.GetDB().Where("key IN ?", []string{"trafficAge", accessHistoryKey, accessDiskKey}).Find(&rows).Error
	values := map[string]string{"trafficAge": defaultValueMap["trafficAge"]}
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	age, parseErr := strconv.Atoi(values["trafficAge"])
	if err != nil || parseErr != nil {
		pauseHistory()
		return 0, false, errors.Join(err, parseErr)
	}
	enabled := age > 0 && values[accessHistoryKey] == "true"
	applyHistoryPolicy(enabled, values[accessDiskKey] == "true")
	return age, enabled, nil
}

// AccessRecords queries this panel and, for the web API only, enabled nodes.
// A recent route can outlive both the connection and the last online probe.
func (s *NodeService) AccessRecords(f accesshistory.Filter, cluster bool) (accesshistory.Result, error) {
	_, enabled, err := refreshAccessHistory()
	if err != nil {
		return accesshistory.Result{}, err
	}
	if !enabled {
		return accesshistory.Result{
			Page: f.Page, Limit: f.Limit, Disabled: true, Items: []accesshistory.Record{},
			Nodes: []string{}, Users: []string{}, Outbounds: []string{}, Unavailable: []string{},
		}, nil
	}
	if !cluster {
		return queryHistory(f)
	}

	var nodes []*model.Node
	if err := database.GetDB().Omit("Baselines").Where("enable = ?", true).Find(&nodes).Error; err != nil {
		return accesshistory.Result{}, err
	}
	names := []string{"local"}
	selected := nodes[:0]
	for _, n := range nodes {
		// The UI needs a distinct label even for a remote named "local".
		// Never fall back to a panel URL or include transport errors.
		if n.Name == "" || n.Name == "local" || strings.Contains(n.Name, "://") || len(n.Name) > 512 {
			n.Name = "node #" + strconv.FormatUint(uint64(n.Id), 10)
		}
		names = append(names, n.Name)
		if f.Node == "" || f.Node == n.Name {
			selected = append(selected, n)
		}
	}
	slices.Sort(names)
	if len(selected) == 0 {
		result, err := queryHistory(f)
		if err != nil {
			return accesshistory.Result{}, err
		}
		result.Nodes = names
		return result, nil
	}

	// Merging page N from every node would miss records: the newest N pages
	// could all belong to one node. Request a bounded prefix from each, keep
	// only that prefix while merging, then slice once. A single selected
	// node can page directly through its entire ring.
	q := f
	combined := f.Node == ""
	if combined {
		q.Page, q.Limit = 1, min(f.Page*f.Limit, accesshistory.MaxLimit)
	}
	result := accesshistory.Result{
		Page: f.Page, Limit: f.Limit, Items: []accesshistory.Record{},
		Users: []string{}, Outbounds: []string{}, Unavailable: []string{},
	}
	if combined {
		result, err = queryHistory(q)
		if err != nil {
			return accesshistory.Result{}, err
		}
		result.Page, result.Limit = f.Page, f.Limit
	}
	result.Nodes = names
	failures := eachNode(selected,
		func(n *model.Node) (accesshistory.Result, error) {
			return s.nodeAccessRecords(n, q)
		},
		func(n *model.Node, part accesshistory.Result) {
			for i := range part.Items {
				part.Items[i].Node = n.Name
			}
			result.Users = append(result.Users, part.Users...)
			result.Outbounds = append(result.Outbounds, part.Outbounds...)
			result.Total += part.Total
			if result.Oldest == 0 || part.Oldest > 0 && part.Oldest < result.Oldest {
				result.Oldest = part.Oldest
			}
			result.Truncated = result.Truncated || part.Truncated
			result.Items = append(result.Items, part.Items...)
			slices.SortStableFunc(result.Items, func(a, b accesshistory.Record) int {
				return cmp.Or(cmp.Compare(b.Time, a.Time), cmp.Compare(a.Node, b.Node))
			})
			if len(result.Items) > q.Limit {
				result.Items = result.Items[:q.Limit]
			}
		})
	for name := range failures {
		result.Unavailable = append(result.Unavailable, name)
		result.Truncated = true
	}
	slices.Sort(result.Unavailable)
	slices.Sort(result.Users)
	result.Users = slices.Compact(result.Users)
	slices.Sort(result.Outbounds)
	result.Outbounds = slices.Compact(result.Outbounds)
	if combined {
		if result.Total > accesshistory.MaxLimit {
			result.MaxPage = (accesshistory.MaxLimit + f.Limit - 1) / f.Limit
			result.Truncated = true
		}
		start := min((f.Page-1)*f.Limit, len(result.Items))
		result.Items = result.Items[start:]
	}
	return result, nil
}

func (s *NodeService) nodeAccessRecords(n *model.Node, f accesshistory.Filter) (accesshistory.Result, error) {
	// Node names belong to this panel, so the remote must not filter on one.
	q := url.Values{
		"user": {f.User}, "domain": {f.Domain}, "outbound": {f.Outbound},
		"from": {strconv.FormatInt(f.From, 10)}, "to": {strconv.FormatInt(f.To, 10)},
		"page": {strconv.Itoa(f.Page)}, "limit": {strconv.Itoa(f.Limit)},
	}
	var part accesshistory.Result
	// Keep the token and search terms on the configured panel. Do not
	// change redirect handling for other users of this pooled transport.
	client := *nodeHTTPClient(n)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	raw, err := s.nodeGet(n, &client, "accessRecords", q)
	if err != nil {
		return part, err
	}
	if err := json.Unmarshal(raw, &part); err != nil ||
		part.Disabled || part.Page != f.Page || part.Limit != f.Limit || part.Items == nil ||
		part.Total < len(part.Items) || part.Total > accessRecordCapacity || len(part.Items) > f.Limit {
		return accesshistory.Result{}, errors.New("unexpected access records response")
	}
	return part, nil
}
