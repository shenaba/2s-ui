package hysteria2

import (
	"github.com/shenaba/2s-ui/core/quicgrace"
	"github.com/shenaba/2s-ui/core/usersession"

	"github.com/sagernet/quic-go"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/tls"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-quic/hysteria2"
)

// UpdateUsers swaps the user table of a running inbound and disconnects
// everyone who just left it -- see the note in tuic/users.go, hysteria2 reuses
// an authenticated session the same way, and a removed user who is still
// connected costs the inbound a rebuild for the same reason.
func (h *Inbound) UpdateUsers(users []option.Hysteria2User) error {
	userList := make([]string, 0, len(users))
	userPasswordList := make([]string, 0, len(users))
	for _, user := range users {
		userList = append(userList, user.Name)
		userPasswordList = append(userPasswordList, user.Password)
	}
	h.service.UpdateUsers(userList, userPasswordList)
	return h.sessions().CloseUsers(usersession.KeepSet(userList)).RestartRequired()
}

// withUserSessions installs the session registry in front of the router. This
// inbound holds the full adapter.Router, so it takes the Router shim.
func withUserSessions(router adapter.Router) adapter.Router {
	return usersession.WrapRouter(router, usersession.BindOnly)
}

func (h *Inbound) sessions() *usersession.Registry {
	return h.router.(*usersession.Router).Registry()
}

// gracefulTLS hands the service a TLS config that listens exactly as sing-quic
// would on its own, except that closing the inbound sends every client a
// CONNECTION_CLOSE instead of leaving it to its idle timeout. Close therefore
// closes the service before the listener: the packet goes out over the socket
// the listener owns. See core/quicgrace.
//
// The options are the ones the service's Start passes to
// qtls.ListenWithOptions itself (sing-quic hysteria2/service.go), which the
// hook does not carry: the obfuscation codec, and with it no version
// negotiation or stateless reset packet in the clear. Leave the codec out and
// the listener speaks plain QUIC to clients that obfuscate (#331).
//
// A realm inbound is not wrapped: its Start also installs a PacketInterceptor
// built from the realm server it starts there, which nothing outside the
// service can reach. It loses the graceful close, not its connectivity.
func gracefulTLS(config tls.ServerConfig, salamanderPassword, geckoPassword string, geckoMinPacketSize, geckoMaxPacketSize int, realm bool) tls.ServerConfig {
	if realm {
		return config
	}
	var codec quic.PacketCodec
	if geckoPassword != "" {
		// NewService fills these defaults in for its own codec; an invalid
		// range fails NewService, so the codec built from it is never used.
		if geckoMinPacketSize == 0 {
			geckoMinPacketSize = geckoDefaultMinPacketSize
		}
		if geckoMaxPacketSize == 0 {
			geckoMaxPacketSize = geckoDefaultMaxPacketSize
		}
		codec = hysteria2.NewGeckoCodec([]byte(geckoPassword), geckoMinPacketSize, geckoMaxPacketSize)
	} else if salamanderPassword != "" {
		codec = hysteria2.NewSalamanderCodec([]byte(salamanderPassword))
	}
	return quicgrace.Wrap(config, quicgrace.Options{
		DisableVersionNegotiationPackets: codec != nil,
		StatelessReset:                   codec == nil,
		PacketCodec:                      codec,
	})
}

// sing-quic's geckoDefaultMinPacketSize and geckoDefaultMaxPacketSize
// (hysteria2/gecko.go), which are unexported. scripts/check-protocol-copies.sh
// pins that file, so a change to them shows up there.
const (
	geckoDefaultMinPacketSize = 512
	geckoDefaultMaxPacketSize = 1200
)

// KickUser cuts the sessions of a user who stays on the inbound -- see
// Core.DisconnectUser.
func (h *Inbound) KickUser(user string) usersession.Result {
	return h.sessions().KickUserSessions(user)
}
