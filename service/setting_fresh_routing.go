package service

import "github.com/shenaba/2s-ui/database"

// Fresh proxy installations keep host DNS for the server's own address
// lookups. Proxied DNS requests go to public DoH instead. Evaluate destination
// IP policy after resolution so the same rules apply to names and IP literals;
// no rule matches on a PROXY-protocol header's source address.
//
// The two reject rules are intentionally explicit: sing-box's private
// matcher doesn't classify the shared address space as private.
const hardenedRoutingConfig = `{
  "log": {"level": "info"},
  "dns": {
    "servers": [
      {"tag": "local", "type": "local"},
      {"tag": "public", "type": "https", "server": "1.1.1.1", "path": "/dns-query"}
    ],
    "rules": [],
    "final": "public"
  },
  "route": {
    "rules": [
      {"action": "sniff"},
      {"protocol": ["dns"], "action": "hijack-dns"},
      {"action": "resolve", "server": "local"},
      {"ip_is_private": true, "action": "reject"},
      {"ip_cidr": ["100.64.0.0/10", "::ffff:100.64.0.0/106"], "action": "reject"}
    ],
    "default_domain_resolver": "local"
  },
  "experimental": {}
}`

func routingConfigDefault(profile string) string {
	if profile == database.HardenedRoutingDefaults {
		return hardenedRoutingConfig
	}
	return defaultConfig
}
