package hysteria2

import (
	"testing"

	"github.com/sagernet/sing-box/common/tls"
	qtls "github.com/sagernet/sing-quic"
)

// stubConfig stands in for the inbound's TLS config. gracefulTLS only decides
// whether to wrap it, so none of its methods is ever called.
type stubConfig struct{ tls.ServerConfig }

// A realm inbound must reach sing-quic unwrapped: its Start installs a
// PacketInterceptor that core/quicgrace has no way to carry, so a wrapped one
// feeds the realm's punch packets to quic-go as QUIC and NAT traversal fails
// -- while every connectivity and graceful-close test still passes, since
// none of them can run a realm server. This pins the decision itself.
func TestGracefulTLSLeavesRealmInboundsUnwrapped(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		salamander, gecko    string
		realm, expectWrapped bool
	}{
		{name: "plain", expectWrapped: true},
		{name: "salamander", salamander: "o", expectWrapped: true},
		{name: "gecko", gecko: "o", expectWrapped: true},
		{name: "realm", realm: true},
		{name: "realm salamander", salamander: "o", realm: true},
		{name: "realm gecko", gecko: "o", realm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := &stubConfig{}
			got := gracefulTLS(config, tc.salamander, tc.gecko, 0, 0, tc.realm)
			if !tc.expectWrapped {
				if got != tls.ServerConfig(config) {
					t.Fatalf("realm inbound got %T, want its own config back", got)
				}
				return
			}
			if got == tls.ServerConfig(config) {
				t.Fatal("config returned unwrapped: closing the inbound would not tell its clients")
			}
			if _, ok := got.(qtls.ServerConfig); !ok {
				t.Fatalf("got %T, which does not take over listening", got)
			}
		})
	}
}
