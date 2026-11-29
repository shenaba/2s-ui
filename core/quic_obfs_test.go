package core

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"golang.org/x/net/proxy"
)

// An obfuscated QUIC inbound has to answer a client that obfuscates (#331).
//
// sing-quic used to obfuscate by wrapping the PacketConn before it listened,
// so the listener core/quicgrace takes over got an obfuscated socket for free.
// It now puts the codec on quic.Transport instead, through ListenOptions the
// ServerConfig hook does not carry, and a wrapper that did not pass it on
// listened in plain QUIC: every obfuscated client timed out while plain ones
// kept working, so nothing short of an obfuscated client could tell.
//
// Driven through sing-box's own outbounds, so each obfuscation is spoken by
// the implementation users run. The plain cases are there to show the harness
// itself works.
func TestObfuscatedQUICInboundsAnswerTheirClients(t *testing.T) {
	target := echoServer(t)
	certPath, keyPath := writeTestCert(t)
	serverTLS := map[string]any{"enabled": true, "alpn": []string{"h3"},
		"certificate_path": certPath, "key_path": keyPath}
	clientTLS := map[string]any{"enabled": true, "server_name": "t.example.com", "insecure": true,
		"alpn": []string{"h3"}}
	salamander := map[string]any{"type": "salamander", "password": "obfs-pass"}
	// No sizes, so the server's codec takes the defaults gracefulTLS restates.
	// This proves it connects, not that those defaults are sing-quic's: gecko
	// uses the sizes only to pad what it sends, never to decode, so a server
	// padding to the wrong range still talks to every client. What guards the
	// values is the pin on hysteria2/gecko.go in check-protocol-copies.sh.
	gecko := map[string]any{"type": "gecko", "password": "obfs-pass"}
	geckoSized := map[string]any{"type": "gecko", "password": "obfs-pass",
		"min_packet_size": 600, "max_packet_size": 1000}
	cases := []struct {
		name     string
		inbound  map[string]any
		outbound map[string]any
	}{
		{"hysteria2",
			map[string]any{"type": "hysteria2", "users": []any{map[string]any{"name": "u", "password": "p"}}},
			map[string]any{"type": "hysteria2", "password": "p"}},
		{"hysteria2 salamander",
			map[string]any{"type": "hysteria2", "obfs": salamander, "users": []any{map[string]any{"name": "u", "password": "p"}}},
			map[string]any{"type": "hysteria2", "obfs": salamander, "password": "p"}},
		{"hysteria2 gecko",
			map[string]any{"type": "hysteria2", "obfs": gecko, "users": []any{map[string]any{"name": "u", "password": "p"}}},
			map[string]any{"type": "hysteria2", "obfs": gecko, "password": "p"}},
		{"hysteria2 gecko sized",
			map[string]any{"type": "hysteria2", "obfs": geckoSized, "users": []any{map[string]any{"name": "u", "password": "p"}}},
			map[string]any{"type": "hysteria2", "obfs": geckoSized, "password": "p"}},
		{"hysteria",
			map[string]any{"type": "hysteria", "up_mbps": 100, "down_mbps": 100,
				"users": []any{map[string]any{"name": "u", "auth_str": "p"}}},
			map[string]any{"type": "hysteria", "up_mbps": 100, "down_mbps": 100, "auth_str": "p"}},
		{"hysteria obfs",
			map[string]any{"type": "hysteria", "up_mbps": 100, "down_mbps": 100, "obfs": "obfs-pass",
				"users": []any{map[string]any{"name": "u", "auth_str": "p"}}},
			map[string]any{"type": "hysteria", "up_mbps": 100, "down_mbps": 100, "obfs": "obfs-pass", "auth_str": "p"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var serverPort int
			startTestCore(t, func() map[string]any {
				serverPort = freeUDPPort(t)
				inbound := map[string]any{"tag": "quic-in", "listen": "127.0.0.1", "listen_port": serverPort, "tls": serverTLS}
				for key, value := range tc.inbound {
					inbound[key] = value
				}
				return map[string]any{
					"log":       map[string]any{"disabled": true},
					"inbounds":  []any{inbound},
					"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
				}
			})

			var mixedPort int
			startTestCore(t, func() map[string]any {
				mixedPort = freeTCPPort(t)
				outbound := map[string]any{"tag": "out", "server": "127.0.0.1", "server_port": serverPort, "tls": clientTLS}
				for key, value := range tc.outbound {
					outbound[key] = value
				}
				return map[string]any{
					"log":       map[string]any{"disabled": true},
					"inbounds":  []any{map[string]any{"type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": mixedPort}},
					"outbounds": []any{outbound},
				}
			})

			socks, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(mixedPort)), nil, proxy.Direct)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := socks.Dial("tcp", target.String())
			if err != nil {
				t.Fatalf("dial through %s: %v", tc.name, err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err = conn.Write([]byte("ping")); err != nil {
				t.Fatal(err)
			}
			if _, err = io.ReadFull(conn, make([]byte, 4)); err != nil {
				t.Fatalf("no echo through %s: %v", tc.name, err)
			}
		})
	}
}
