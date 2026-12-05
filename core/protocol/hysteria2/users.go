package hysteria2

import (
	"github.com/shenaba/2s-ui/core/quicgrace"
	"github.com/shenaba/2s-ui/core/usersession"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/tls"
	"github.com/sagernet/sing-box/option"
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
// hook does not carry: with obfuscation on, no version negotiation or
// stateless reset packet in the clear. The obfuscation itself is already on
// the conn the hook is handed -- Start wraps the socket in salamander or gecko
// before it listens -- so nothing here restates it (see quicgrace.Options).
//
// A realm inbound is not wrapped. Since 1.14.7 its Start no longer installs a
// PacketInterceptor -- the realm's punch packets are filtered by the PacketConn
// it hands the listener, which the hook would receive like any other -- so
// wrapping one would no longer break NAT traversal. But its Close deregisters
// from the realm server first, for up to five seconds, before the listener
// closes, and nothing here can run a realm server to show that the
// CONNECTION_CLOSE still goes out after that. Until something can, it keeps
// sing-quic's own listener and loses only the graceful close.
func gracefulTLS(config tls.ServerConfig, obfuscated, realm bool) tls.ServerConfig {
	if realm {
		return config
	}
	return quicgrace.Wrap(config, quicgrace.Options{
		DisableVersionNegotiationPackets: obfuscated,
		StatelessReset:                   !obfuscated,
	})
}

// KickUser cuts the sessions of a user who stays on the inbound -- see
// Core.DisconnectUser.
func (h *Inbound) KickUser(user string) usersession.Result {
	return h.sessions().KickUserSessions(user)
}
