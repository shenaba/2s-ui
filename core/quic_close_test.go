package core

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/sagernet/quic-go"
	"github.com/sagernet/sing-quic/hysteria"
	"github.com/sagernet/sing-quic/hysteria2"
)

// Removing a QUIC inbound has to tell its clients. This is how the panel
// disconnects a removed QUIC user at all -- the user-table swap returns
// ErrRestartRequired and the inbound is rebuilt -- and without a
// CONNECTION_CLOSE each client found out only from its own idle timeout, so
// "reconnects once" meant "hangs for up to 30 seconds, then reconnects".
//
// core/quicgrace has its own tests; this one is about the wiring: the copies
// have to route their listener through it, and the service has to close
// before the listener closes the socket the packet goes out on -- which since
// sing-box 1.14.3 is the order the copies' Start registers the two with its
// scope, and which RemoveInbound reaches through core/managers.go. Get any of
// it wrong and the package tests still pass while nothing reaches a client.
func TestRemovingAQUICInboundTellsItsClients(t *testing.T) {
	certPath, keyPath := writeTestCert(t)
	quicTLS := map[string]any{
		"enabled": true, "server_name": "t.example.com", "alpn": []string{"h3"},
		"certificate_path": certPath, "key_path": keyPath,
	}
	// The obfuscated cases are why the client obfuscates its socket: an
	// obfuscated inbound must keep its graceful close too, and the obvious fix
	// for #331 -- not wrapping an obfuscated listener at all -- would have
	// given it up.
	for _, tc := range []struct {
		name    string
		options map[string]any
		obfs    func(net.PacketConn) net.PacketConn
	}{
		{"hysteria", map[string]any{"type": "hysteria", "up_mbps": 100, "down_mbps": 100,
			"users": []any{map[string]any{"name": "u", "auth_str": "p"}}}, nil},
		{"hysteria obfs", map[string]any{"type": "hysteria", "up_mbps": 100, "down_mbps": 100, "obfs": "o",
			"users": []any{map[string]any{"name": "u", "auth_str": "p"}}},
			func(c net.PacketConn) net.PacketConn { return hysteria.NewXPlusPacketConn(c, []byte("o")) }},
		{"hysteria2", map[string]any{"type": "hysteria2",
			"users": []any{map[string]any{"name": "u", "password": "p"}}}, nil},
		{"hysteria2 salamander", map[string]any{"type": "hysteria2", "obfs": map[string]any{"type": "salamander", "password": "o"},
			"users": []any{map[string]any{"name": "u", "password": "p"}}},
			func(c net.PacketConn) net.PacketConn { return hysteria2.NewSalamanderConn(c, []byte("o")) }},
		{"hysteria2 gecko", map[string]any{"type": "hysteria2", "obfs": map[string]any{"type": "gecko", "password": "o"},
			"users": []any{map[string]any{"name": "u", "password": "p"}}},
			func(c net.PacketConn) net.PacketConn { return hysteria2.NewGeckoConn(c, []byte("o"), 512, 1200) }},
		{"tuic", map[string]any{"type": "tuic", "congestion_control": "cubic",
			"users": []any{map[string]any{"name": "u", "uuid": "2dd61d93-75d8-4da4-ac0e-6aece7eac365", "password": "p"}}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The probed port is free only until the probe closes; something
			// running in parallel can take it before the core binds it. A few
			// fresh ports rather than one flaky failure.
			var c *Core
			var port int
			var err error
			for attempt := 0; attempt < 3; attempt++ {
				port = freeUDPPort(t)
				inbound := map[string]any{"tag": tc.name + "-in", "listen": "127.0.0.1", "listen_port": port, "tls": quicTLS}
				for key, value := range tc.options {
					inbound[key] = value
				}
				var raw []byte
				raw, err = json.Marshal(map[string]any{
					"log":       map[string]any{"disabled": true},
					"inbounds":  []any{inbound},
					"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
				})
				if err != nil {
					t.Fatal(err)
				}
				c = NewCore()
				if err = c.Start(raw); err == nil {
					break
				}
				skipIfFeatureMissing(t, err)
			}
			if err != nil {
				t.Fatalf("start core: %v", err)
			}
			t.Cleanup(func() { _ = c.Stop() })

			// A bare QUIC handshake is enough: the session exists from the
			// moment it is accepted, before any protocol authentication, and
			// that session is what a rebuild used to strand.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			pc, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pc.Close() })
			var clientConn net.PacketConn = pc
			if tc.obfs != nil {
				clientConn = tc.obfs(pc)
			}
			transport := &quic.Transport{Conn: clientConn}
			t.Cleanup(func() { _ = transport.Close() })
			client, err := transport.Dial(ctx, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port},
				&tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h3"}},
				&quic.Config{MaxIdleTimeout: 30 * time.Second})
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			t.Cleanup(func() { _ = client.CloseWithError(0, "") })
			// The server accepts asynchronously; give it a moment to hand the
			// connection to the service, which is what the wrapper tracks.
			time.Sleep(200 * time.Millisecond)

			if err := c.RemoveInbound(tc.name + "-in"); err != nil {
				t.Fatalf("remove inbound: %v", err)
			}

			select {
			case <-client.Context().Done():
				if cause := context.Cause(client.Context()); !isGracefulClose(cause) {
					t.Fatalf("client ended with %v, want the server's graceful close", cause)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("client was not told: it would sit out its idle timeout")
			}
		})
	}
}

// isGracefulClose reports whether the client was told by quicgrace in
// particular: application error 0, or -- for a connection closed before its
// handshake completed -- the transport close QUIC substitutes for it, which
// carries the APPLICATION_ERROR code (RFC 9000, 10.2.3). Any other remote error
// would be the server ending the session some other way, which is not what
// this test is about. The same predicate as core/quicgrace's tests.
func isGracefulClose(err error) bool {
	var appErr *quic.ApplicationError
	if errors.As(err, &appErr) {
		return appErr.Remote && appErr.ErrorCode == 0
	}
	var transportErr *quic.TransportError
	return errors.As(err, &transportErr) && transportErr.Remote &&
		transportErr.ErrorCode == quic.ApplicationErrorErrorCode
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()
	return port
}
