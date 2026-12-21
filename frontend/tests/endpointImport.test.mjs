import assert from 'node:assert/strict'
import { test } from 'node:test'
import { detectFormat, hasOpenVPNTrustAnchors, maxImportSize, parseEndpoints, uniqueTag } from '../src/plugins/endpointImport.ts'

const key = n => Buffer.alloc(32, n).toString('base64')
const wg = `[Interface]
PrivateKey = ${key(1)}
Address = 192.0.2.42
Address = 2001:db8::42
ListenPort = 51820
DNS = 192.0.2.53
PostUp = ignored-example

[Peer]
PublicKey = ${key(2)}
PresharedKey = ${key(3)}
Endpoint = [2001:db8::1]:51821
AllowedIPs = 192.0.2.0/24, 2001:db8::/64
PersistentKeepalive = 25

[Peer]
PublicKey = ${key(4)}
AllowedIPs = 198.51.100.42/32
`

const ovpn = `client
dev tun
proto tcp-client
remote "vpn.example.com" 443 # preferred remote
remote backup.example.com 1194 udp
resolv-retry infinite
nobind
cipher AES-256-CBC
data-ciphers AES-256-GCM:CHACHA20-POLY1305
auth SHA256
remote-cert-tls server
verify-x509-name "Demo VPN" name
auth-user-pass
key-direction 1
up ignored-example
<auth-user-pass>
test-user
fictional-password
</auth-user-pass>
<ca>
-----BEGIN CERTIFICATE-----
SYNTHETIC
-----END CERTIFICATE-----
</ca>
<tls-auth>
-----BEGIN OpenVPN Static key V1-----
synthetic-material
-----END OpenVPN Static key V1-----
</tls-auth>`

test('format auto-detection distinguishes INI from a JSON list', () => {
  assert.equal(detectFormat(wg), 'wireguard')
  assert.equal(detectFormat(ovpn), 'openvpn')
  assert.equal(detectFormat('  [{"type":"wireguard"}]'), 'json')
})

test('WireGuard keeps private material, IPv4/IPv6 and peer options, but not host hooks', () => {
  const [{ endpoint, notes }] = parseEndpoints(wg)
  assert.deepEqual(endpoint.address, ['192.0.2.42/32', '2001:db8::42/128'])
  assert.equal(endpoint.private_key, key(1))
  assert.equal(endpoint.listen_port, 51820)
  assert.deepEqual(endpoint.peers[0], {
    address: '2001:db8::1', port: 51821, public_key: key(2), pre_shared_key: key(3),
    allowed_ips: ['192.0.2.0/24', '2001:db8::/64'], persistent_keepalive_interval: 25,
  })
  assert.equal(endpoint.peers[1].address, '')
  assert.equal(endpoint.PostUp, undefined)
  assert.ok(notes.some(n => n.includes('postup')))
  assert.ok(notes.some(n => n.includes('dns')))
})

test('WireGuard refuses structural errors instead of creating permissive defaults', () => {
  assert.throws(() => parseEndpoints(wg.replace('51821', '99999')), /invalid WireGuard port/i)
  assert.throws(() => parseEndpoints(wg.replace('192.0.2.0/24, ', '192.0.2.0/33, ')), /network prefix/i)
  assert.throws(() => parseEndpoints(wg.replace('AllowedIPs = 192.0.2.0/24, 2001:db8::/64', '')), /AllowedIPs/)
  assert.throws(() => parseEndpoints(wg.replace(key(1), 'not-a-key')), /PrivateKey/)
})

test('OpenVPN imports inline material and authentication without adopting process directives', () => {
  const [{ endpoint, notes }] = parseEndpoints(ovpn)
  assert.equal(endpoint.type, 'openvpn-client')
  assert.equal(endpoint.network, 'tcp')
  assert.equal(endpoint.server, 'vpn.example.com')
  assert.equal(endpoint.server_port, 443)
  assert.equal(endpoint.username, 'test-user')
  assert.equal(endpoint.password, 'fictional-password')
  assert.deepEqual(endpoint.data_ciphers, ['AES-256-GCM', 'CHACHA20-POLY1305'])
  assert.equal(endpoint.data_ciphers_fallback, 'AES-256-CBC')
  assert.equal(endpoint.tls.server_name, 'Demo VPN')
  assert.equal(endpoint.tls.remote_certificate_tls, 'server')
  assert.equal(endpoint.tls.control_wrap.direction, 'client')
  assert.match(endpoint.tls.certificate[0], /BEGIN CERTIFICATE/)
  assert.equal(endpoint.up, undefined)
  assert.ok(notes.some(n => n.includes('first OpenVPN remote')))
  assert.ok(notes.some(n => n.includes('ignored: up')))
})

test('OpenVPN does not copy paths, drop mandatory verification or switch security defaults off', () => {
  for (const config of [
    'remote host.example 1194\nca local.crt',
    'remote host.example 1194\ntls-auth local.key',
    'remote host.example 1194\ntls-verify local-verifier',
    'remote host.example 1194\nremote-cert-tls none',
    'remote host.example 1194\n<ca>\nnot-closed',
  ]) assert.throws(() => parseEndpoints(config))
  const [{ endpoint }] = parseEndpoints('remote host.example 1194')
  assert.equal(endpoint.tls.remote_certificate_tls, undefined)
  assert.equal(hasOpenVPNTrustAnchors(endpoint.tls), false)
  assert.equal(hasOpenVPNTrustAnchors({ certificate: ['fixture'] }), true)
  assert.equal(hasOpenVPNTrustAnchors({ peer_fingerprint: ['fixture'] }), true)
  assert.equal(hasOpenVPNTrustAnchors({ certificate: [''] }), false)
})

test('OpenVPN static-key profiles require inline material and a usable peer', () => {
  const text = 'remote 192.0.2.1\nifconfig 198.51.100.1 198.51.100.2\ncipher AES-256-CBC\n<secret>\nfixture\n</secret>\n'
  const [{ endpoint }] = parseEndpoints(text)
  assert.equal(endpoint.mode, 'static_key')
  assert.deepEqual(endpoint.static_key, ['fixture'])
  assert.equal(endpoint.peer_address, '198.51.100.2')
  assert.equal(endpoint.tls, undefined)
  assert.throws(() => parseEndpoints(text.replace('cipher AES-256-CBC\n', '')), /cipher/)
})

test('sing-box accepts object, list and full config without changing foreign rows', () => {
  const item = { type: 'openvpn-client', tag: 'office.example', id: 9, tls_id: 3, server: 'vpn.example', tls: { certificate: ['fixture'] } }
  for (const json of [item, [item], { log: {}, endpoints: [item] }]) {
    const [{ endpoint, notes }] = parseEndpoints(JSON.stringify(json))
    assert.equal(endpoint.id, undefined)
    assert.equal(endpoint.tls_id, undefined)
    assert.equal(endpoint.tag, 'office.example')
    assert.deepEqual(endpoint.tls, { certificate: ['fixture'] })
    assert.ok(notes.length)
  }
  const [{ endpoint }] = parseEndpoints('{"type":"wireguard","address":"192.0.2.42/32"}')
  assert.deepEqual(endpoint.address, ['192.0.2.42/32'])
  assert.deepEqual(endpoint.peers, [])
})

test('sing-box rejects unsafe or oversized import data; parser errors do not reveal secrets', () => {
  assert.throws(() => parseEndpoints('{"type":"openvpn-client","tls":{"certificate_path":"local.crt"}}'), /local paths/i)
  assert.throws(() => parseEndpoints('{"type":"openconnect","tls":{"insecure":true}}'), /insecure/i)
  assert.throws(() => parseEndpoints('{"type":"warp"}'), /WARP/i)
  assert.throws(() => parseEndpoints('{"type":"vless"}'), /endpoint type/i)
  assert.throws(() => parseEndpoints('{"password":private-fixture}'), { message: 'Invalid sing-box JSON.' })
  assert.throws(() => parseEndpoints('a'.repeat(maxImportSize + 1)), /512 KiB/)
})

test('tags retain literal dots and avoid existing endpoint/inbound/outbound names', () => {
  const taken = new Set(['office.example', 'office.example-2'])
  assert.equal(uniqueTag('office.example', taken), 'office.example-3')
  assert.equal(uniqueTag('my office', taken), 'my-office')
})
