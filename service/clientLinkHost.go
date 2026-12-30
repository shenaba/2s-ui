package service

import (
	"encoding/json"

	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
)

// Prefer the request host, then the last advertised host and finally the
// legacy snapshot. No derived link may direct a subscriber to loopback.
func linkHostFor(inbound *model.Inbound, hostname string) string {
	if util.LinkHostUsable(hostname) {
		return hostname
	}
	if host := util.BareHost(inbound.LinkHost); util.LinkHostUsable(host) {
		return host
	}
	if len(inbound.OutJson) > 0 {
		var snapshot struct{ Server string }
		if err := json.Unmarshal(inbound.OutJson, &snapshot); err == nil {
			if server := util.BareHost(snapshot.Server); util.LinkHostUsable(server) {
				return server
			}
		}
	}
	return ""
}
