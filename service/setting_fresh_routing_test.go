package service

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"github.com/sagernet/sing-box/adapter"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/route/rule"
	M "github.com/sagernet/sing/common/metadata"
)

func TestFreshRoutingDefaultsSeedAndReset(t *testing.T) {
	newResetDB(t)
	settings := &SettingService{}
	assertBaseRoutingConfig(t, settings, hardenedRoutingConfig)
	got, err := settings.GetAllSetting()
	if err != nil {
		t.Fatal(err)
	}
	if _, visible := (*got)[database.RoutingDefaultsProfileKey]; visible {
		t.Fatal("internal routing profile reached the settings form")
	}
	row, err := settings.getSetting("config")
	if err != nil || row.Value != hardenedRoutingConfig {
		t.Fatalf("settings enumeration did not persist the fresh defaults: %+v, %v", row, err)
	}
	const custom = `{"log":{"level":"warn"}}`
	if err := settings.SetConfig(custom); err != nil {
		t.Fatal(err)
	}
	assertBaseRoutingConfig(t, settings, custom)
	if err := settings.ResetSettings(); err != nil {
		t.Fatal(err)
	}
	assertBaseRoutingConfig(t, settings, hardenedRoutingConfig)
}

func TestFreshRoutingDefaultsDoNotBackfillExistingDatabases(t *testing.T) {
	for _, tc := range []struct {
		name, custom string
	}{
		{"old DB without a base config", ""},
		{"old DB with a custom base config", `{"log":{"level":"warn"},"dns":{"servers":[],"rules":[]},"route":{"rules":[]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.db")
			if err := database.OpenDB(path); err != nil {
				t.Fatal(err)
			}
			defer database.CloseDBForTest()
			db := database.GetDB()
			if err := db.Migrator().CreateTable(&model.Setting{}); err != nil {
				t.Fatal(err)
			}
			// A prior install already enabled PROXY protocol for a trusted
			// subnet. No new base config may touch that setting.
			const trusted = "192.0.2.0/24"
			if err := db.Create(&model.Setting{Key: "proxyProtoTrusted", Value: trusted}).Error; err != nil {
				t.Fatal(err)
			}
			want := defaultConfig
			if tc.custom != "" {
				want = tc.custom
				if err := db.Create(&model.Setting{Key: "config", Value: want}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := database.CloseDBForTest(); err != nil {
				t.Fatal(err)
			}
			if err := database.InitDB(path); err != nil {
				t.Fatal(err)
			}

			settings := &SettingService{}
			assertBaseRoutingConfig(t, settings, want)
			got, err := settings.GetAllSetting()
			if err != nil {
				t.Fatal(err)
			}
			if (*got)["proxyProtoTrusted"] != trusted {
				t.Fatalf("existing PROXY protocol trust changed")
			}
			assertBaseRoutingConfig(t, settings, want)
			if _, err := settings.getSetting(database.RoutingDefaultsProfileKey); !database.IsNotFound(err) {
				t.Fatalf("existing database got a new routing profile: %v", err)
			}
		})
	}
}

func assertBaseRoutingConfig(t *testing.T, s *SettingService, want string) {
	t.Helper()
	raw, err := s.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if raw != want {
		t.Fatalf("routing config changed: got %s, want %s", raw, want)
	}
}

func TestHardenedRoutingDefaultsCorePolicy(t *testing.T) {
	newResetDB(t)
	raw, err := (&ConfigService{}).GetConfig("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := core.Context(context.Background(), core.InboundRegistry(), core.OutboundRegistry(),
		core.EndpointRegistry(), core.DNSTransportRegistry(), core.ServiceRegistry(), core.CertificateProviderRegistry())
	var opts option.Options
	if err := opts.UnmarshalJSONContext(ctx, *raw); err != nil {
		t.Fatalf("parse assembled sing-box config: %v", err)
	}
	if opts.DNS == nil || opts.Route == nil {
		t.Fatal("fresh config is missing DNS or routing")
	}
	var localTag, publicTag string
	for _, server := range opts.DNS.Servers {
		switch server.Type {
		case C.DNSTypeLocal:
			localTag = server.Tag
		case C.DNSTypeHTTPS:
			o, ok := server.Options.(*option.RemoteHTTPSDNSServerOptions)
			if !ok || o.Server != "1.1.1.1" || o.Path != "/dns-query" {
				t.Fatalf("default DoH options are invalid: %+v", o)
			}
			publicTag = server.Tag
		}
	}
	if localTag == "" || publicTag == "" || opts.DNS.Final != publicTag || len(opts.DNS.Rules) != 0 ||
		opts.Route.DefaultDomainResolver == nil || opts.Route.DefaultDomainResolver.Server != localTag {
		t.Fatalf("proxied and local DNS are not separated")
	}

	routeRules := opts.Route.Rules
	wantOrder := []string{C.RuleActionTypeSniff, C.RuleActionTypeHijackDNS,
		C.RuleActionTypeResolve, C.RuleActionTypeReject, C.RuleActionTypeReject}
	if len(routeRules) != len(wantOrder) {
		t.Fatalf("fresh config has %d rules, want %d", len(routeRules), len(wantOrder))
	}
	var rejectRules []adapter.Rule
	for i, action := range wantOrder {
		current := routeRules[i].DefaultOptions
		if current.Action != action {
			t.Fatalf("rule %d action is %q, want %q", i, current.Action, action)
		}
		if action == C.RuleActionTypeResolve && current.ResolveOptions.Server != localTag {
			t.Fatal("destination lookup did not use the local DNS server")
		}
		if action == C.RuleActionTypeReject {
			r, err := rule.NewRule(ctx, log.NewNOPFactory().Logger(), routeRules[i], true)
			if err != nil {
				t.Fatalf("build destination rejection rule: %v", err)
			}
			rejectRules = append(rejectRules, r)
		}
	}
	for _, tc := range []struct {
		addr   string
		reject bool
	}{
		{"127.0.0.1", true}, {"10.23.4.5", true}, {"172.19.1.2", true},
		{"192.168.3.2", true}, {"169.254.1.1", true}, {"100.65.1.1", true},
		{"::1", true}, {"fd10::1", true}, {"fe80::1", true},
		{"::ffff:100.65.1.1", true}, {"203.0.113.8", false}, {"2001:db8::27", false},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			destination := netip.MustParseAddr(tc.addr)
			for _, resolved := range []bool{false, true} {
				md := adapter.InboundContext{
					// A trusted forwarder may supply a private source; it
					// must not make a public destination match either rule.
					Source: M.Socksaddr{Addr: netip.MustParseAddr("10.1.2.3")},
				}
				if resolved {
					md.Destination = M.Socksaddr{Fqdn: "fixture.example"}
					md.DestinationAddresses = []netip.Addr{destination}
				} else {
					md.Destination = M.Socksaddr{Addr: destination}
				}
				rejected := false
				for _, r := range rejectRules {
					probe := md
					rejected = r.Match(&probe) || rejected
				}
				if rejected != tc.reject {
					t.Errorf("resolved=%v matched reject rules=%v, want %v", resolved, rejected, tc.reject)
				}
			}
		})
	}
}
