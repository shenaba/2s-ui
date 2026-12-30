package sub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/logger"
	"github.com/shenaba/2s-ui/service"
	"github.com/shenaba/2s-ui/service/openvpn"
	"golang.org/x/sync/errgroup"
)

// Each node owns its own PKI. Look up its subscription port on the panel,
// then fetch the signed profiles without sending the panel token there.
func fetchNodeProfiles(ctx context.Context, n *model.Node, subID string) (map[string]string, error) {
	u, err := url.Parse(n.BaseUrl)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid node address")
	}
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: service.NodeTLSConfig(n)},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	webPath := strings.Trim(n.WebPath, "/")
	if webPath == "" && n.WebPath == "" {
		webPath = "app"
	}
	settingsURL := (&url.URL{Scheme: u.Scheme, Host: u.Host}).JoinPath(webPath, "apiv2/settings")
	var settings struct {
		Success bool
		Obj     struct{ SubPort, SubCertFile, SubCertMode, SubNginx, SubPath string }
	}
	if err := getNodeJSON(ctx, client, settingsURL.String(), n.Token, 1<<20, &settings); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	if !settings.Success {
		return nil, errors.New("node rejected settings request")
	}
	sub := settings.Obj
	// Match GetFinalSubURI. A reverse proxy serves TLS on the public
	// port, while ACME has no manually configured certificate file.
	if sub.SubNginx == "true" {
		sub.SubPort = "443"
	}
	if sub.SubPort == "" {
		sub.SubPort = "2096"
	}
	port, err := strconv.ParseUint(sub.SubPort, 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("invalid subscription port")
	}
	if sub.SubPath == "" {
		sub.SubPath = "/sub/"
	}
	scheme := "http"
	if sub.SubNginx == "true" || sub.SubCertMode == "acme" || sub.SubCertFile != "" {
		scheme = "https"
	}
	base := (&url.URL{Scheme: scheme, Host: net.JoinHostPort(u.Hostname(), sub.SubPort)}).JoinPath(sub.SubPath, "pritunl")
	var profiles map[string]string
	if err := getNodeJSON(ctx, client, base.String()+"/"+url.PathEscape(subID), "", 8<<20, &profiles); err != nil {
		return nil, fmt.Errorf("profiles: %w", err)
	}
	return profiles, nil
}

func getNodeJSON(ctx context.Context, client *http.Client, endpoint, token string, limit int64, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Token", token)
	}
	resp, err := client.Do(req)
	if err != nil {
		// url.Error includes the subscriber's private URL.
		var e *url.Error
		if errors.As(err, &e) {
			return e.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return errors.New("node response too large")
	}
	return json.Unmarshal(data, dest)
}

// Filter before making any requests. Mirrors are scoped to a single node,
// even when two operators gave their listeners the same description.
func mergeNodeProfiles(ctx context.Context, out map[string]string, subID string, bound map[uint]bool) error {
	if len(bound) == 0 {
		return nil
	}
	db := database.GetDB().WithContext(ctx)
	var rows []model.Inbound
	if err := db.Select("id", "node_id", "tag").Where("type = ? AND node_id IS NOT NULL AND enable = ?", "openvpn", true).Find(&rows).Error; err != nil {
		return err
	}
	byNode := map[uint][]model.Inbound{}
	for _, row := range rows {
		id := *row.NodeId
		byNode[id] = append(byNode[id], row)
	}
	allowed := map[uint]map[string]bool{}
	var ids []uint
	for id, replicas := range byNode {
		names := map[string]bool{}
		for _, row := range boundInbounds(replicas, bound) {
			names[openvpn.DisplayNodeName(row.Tag)+".ovpn"] = true
		}
		if len(names) > 0 {
			allowed[id] = names
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var nodes []model.Node
	if err := db.Where("enable = ? AND id IN ?", true, ids).Order("id").Find(&nodes).Error; err != nil {
		return err
	}

	// Parallel I/O, deterministic merge order. One unavailable node must
	// neither cancel the rest nor change which profile keeps its short name.
	results := make([]map[string]string, len(nodes))
	var group errgroup.Group
	group.SetLimit(4)
	for i := range nodes {
		group.Go(func() error {
			profiles, err := fetchNodeProfiles(ctx, &nodes[i], subID)
			if err != nil {
				if ctx.Err() == nil {
					logger.Warning("sub/pritunl: node ", nodes[i].Name, ": ", err)
				}
				return nil
			}
			results[i] = profiles
			return nil
		})
	}
	_ = group.Wait()
	for i, profiles := range results {
		for name, text := range profiles {
			if !allowed[nodes[i].Id][name] {
				continue
			}
			if _, exists := out[name]; exists {
				name = nodes[i].Name + " / " + name
			}
			out[name] = text
		}
	}
	return nil
}
