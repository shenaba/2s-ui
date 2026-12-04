package hysteria2

import (
	"testing"

	"github.com/sagernet/sing-box/common/tls"
	qtls "github.com/sagernet/sing-quic"
)

// stubConfig stands in for the inbound's TLS config. gracefulTLS only decides
// whether to wrap it, so none of its methods is ever called.
type stubConfig struct{ tls.ServerConfig }

// A realm inbound reaches sing-quic unwrapped (see gracefulTLS for why), and
// none of the connectivity or graceful-close tests can run a realm server to
// notice a change to that. This pins the decision itself.
func TestGracefulTLSLeavesRealmInboundsUnwrapped(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		obfuscated, realm, expectWrapped bool
	}{
		{name: "plain", expectWrapped: true},
		{name: "obfuscated", obfuscated: true, expectWrapped: true},
		{name: "realm", realm: true},
		{name: "realm obfuscated", obfuscated: true, realm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := &stubConfig{}
			got := gracefulTLS(config, tc.obfuscated, tc.realm)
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
