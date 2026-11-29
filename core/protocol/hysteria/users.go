package hysteria

import (
	"github.com/shenaba/2s-ui/core/quicgrace"
	"github.com/shenaba/2s-ui/core/usersession"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/tls"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-quic/hysteria"
)

// UpdateUsers swaps the user table of a running inbound and disconnects
// everyone who just left it -- see the note in tuic/users.go, hysteria reuses
// an authenticated session the same way, and a removed user who is still
// connected costs the inbound a rebuild for the same reason.
func (h *Inbound) UpdateUsers(users []option.HysteriaUser) error {
	userList := make([]string, 0, len(users))
	userPasswordList := make([]string, 0, len(users))
	for _, user := range users {
		userList = append(userList, user.Name)
		var password string
		if user.AuthString != "" {
			password = user.AuthString
		} else {
			password = string(user.Auth)
		}
		userPasswordList = append(userPasswordList, password)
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
// qtls.ListenWithOptions itself (sing-quic hysteria/service.go), which the hook
// does not carry: the xplus codec when obfs is set, and nothing else. Leave
// the codec out and the listener speaks plain QUIC to clients that obfuscate
// (#331).
func gracefulTLS(config tls.ServerConfig, obfs string) tls.ServerConfig {
	var options quicgrace.Options
	if obfs != "" {
		options.PacketCodec = hysteria.NewXPlusCodec([]byte(obfs))
	}
	return quicgrace.Wrap(config, options)
}

// KickUser cuts the sessions of a user who stays on the inbound -- see
// Core.DisconnectUser.
func (h *Inbound) KickUser(user string) usersession.Result {
	return h.sessions().KickUserSessions(user)
}
