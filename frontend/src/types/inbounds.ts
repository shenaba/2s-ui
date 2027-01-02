import { iMultiplex } from "./multiplex"
import { iTls } from "./tls"
import { Dial } from "./dial"
import { Transport } from "./transport"
import RandomUtil from "@/plugins/randomUtil"
import { QuicFields } from './httpClient'
import { BBRProfile, Hysteria2Obfs, Hysteria2Realm } from './hysteria2'

export const InTypes = {
  Direct: 'direct',
  Mixed: 'mixed',
  SOCKS: 'socks',
  HTTP: 'http',
  Shadowsocks: 'shadowsocks',
  Snell: 'snell',
  VMess: 'vmess',
  Trojan: 'trojan',
  Naive: 'naive',
  Hysteria: 'hysteria',
  ShadowTLS: 'shadowtls',
  TUIC: 'tuic',
  Hysteria2: 'hysteria2',
  VLESS: 'vless',
  AnyTls: 'anytls',
  Mieru: 'mieru',
  Tun: 'tun',
  Redirect: 'redirect',
  TProxy: 'tproxy',
  Cloudflared: 'cloudflared',
  Openvpn: 'openvpn',
}

type InType = typeof InTypes[keyof typeof InTypes]

// The inbounds that can read a PROXY protocol header (#260): the TCP protocols
// the panel carries its own copy of. Keep in step with proxyProtocolTypes in
// service/inboundProxyProtocol.go, which refuses the rest on save.
export const ProxyProtocolTypes: string[] = [InTypes.VLESS, InTypes.VMess, InTypes.Trojan, InTypes.AnyTls]

// The inbounds clients can be bound to (shadowtls only from version 3). Keep in
// step with inboundTypesWithUsers in service/inbounds.go: the inbound drawer and
// the node import modal both gate the clients picker on it.
export const InboundTypesWithUsers: string[] = [
  'mixed', 'socks', 'http', 'shadowsocks', 'snell', 'vmess', 'trojan', 'naive',
  'hysteria', 'shadowtls', 'tuic', 'hysteria2', 'vless', 'anytls', 'mieru', 'openvpn',
]

export interface Addr {
  server: string
  server_port: number
  tls?: boolean
  insecure?: boolean
  server_name?: string
  remark?: string
}

// Moves the Multi Domain rows that sit on an inbound's old listen port to its
// new one (#216). Such a row pointed straight at this listener, so leaving it
// behind sends every generated link to a closed port. A row on any other port
// is fronted by something else -- a CDN, a NAT forward -- and is the
// operator's to change. Loose equality on purpose: v-model.number leaves a
// string in the field when its input does not parse as a number.
export function followListenPort(addrs: Addr[] | undefined, oldPort: number | undefined, newPort: number | undefined): Addr[] | undefined {
  if (!Array.isArray(addrs) || !oldPort || !newPort || oldPort == newPort) return addrs
  return addrs.map(a => a && a.server_port == oldPort ? { ...a, server_port: newPort } : a)
}

// The NAT mapping and filtering behaviours 1.14 made configurable. Carried by
// everything that owns a UDP NAT -- tun and tproxy here, the WireGuard endpoint
// in endpoints.ts. Absent means endpoint_independent, sing-box's default.
export interface UdpNatFields {
  udp_mapping?: string
  udp_filtering?: string
  udp_nat_max?: number
}

export interface Listen {
  listen: string
  listen_port: number
  tcp_fast_open?: boolean
  tcp_multi_path?: boolean
  udp_fragment?: boolean
  udp_timeout?: string
  detour?: string
  proxy_protocol?: boolean
  disable_tcp_keep_alive?: boolean
  tcp_keep_alive?: string
  tcp_keep_alive_interval?: string
}

interface InboundBasics extends Listen {
  id: number
  type: InType
  tag: string
  // false keeps the inbound but runs nothing for it: it is out of the core and
  // its links are out of every subscription. Absent on a new one means on; an
  // edit that leaves it out keeps what is stored.
  enable?: boolean
  // The traffic cap and the server's counters (#289). Panel-only like the
  // fields above; a save never writes up/down.
  volume?: number
  autoReset?: boolean
  resetDays?: number
  resetDayOfMonth?: number
  nextReset?: number
  up?: number
  down?: number
  tls_id: number
  // List projection: replicas have tls_id 0 but carry their node-side TLS state here.
  tls_enabled?: boolean
  // Set when this inbound is a read-only replica of one living on a node.
  node_id?: number
  addrs?: Addr[]
  out_json?: any
}

interface ShadowTLSHandShake extends Dial {
  server: string
  server_port: number
}

export interface Direct extends InboundBasics {
  network?: "udp" | "tcp"
  override_address?: string
  override_port?: number
}
export interface Mixed extends InboundBasics {}
export interface SOCKS extends InboundBasics {}
export interface HTTP extends InboundBasics {}
export interface Shadowsocks extends InboundBasics {
  method: string
  password: string
  network?: "udp" | "tcp"
  multiplex?: iMultiplex
  managed?: boolean
}
export interface VMess extends InboundBasics {
  tls: iTls
  multiplex?: iMultiplex
  transport?: Transport
}
export interface Trojan extends InboundBasics {
  tls: iTls
  fallback?: {
    server: string
    server_port: number
  }
  multiplex?: iMultiplex
  transport?: Transport
}
export interface Naive extends InboundBasics {
  // Still a sing-box 1.14 option, still written by the Network control in the
  // naive form, and still what util/genLink.go picks the link scheme from.
  network?: "udp" | "tcp"
  tls: iTls,
  quic_congestion_control?: "" | "bbr" | "bbr2" | "cubic" | "reno"
}
// The QUIC fields replace hysteria's own recv_window_conn, recv_window_client,
// max_conn_client and disable_mtu_discovery, which sing-box still reads but has
// deprecated.
export interface Hysteria extends InboundBasics, QuicFields {
  up_mbps: number
  down_mbps: number
  obfs?: string
}
export interface ShadowTLS extends InboundBasics {
  version: 1|2|3
  password?: string
  handshake: ShadowTLSHandShake
  handshake_for_server_name?: {
    [server_name: string]: ShadowTLSHandShake
  }
  strict_mode?: boolean
  wildcard_sni?: string
}
export interface VLESS extends InboundBasics {
  multiplex?: iMultiplex
  transport?: Transport
  tls: iTls
}

export interface AnyTls extends InboundBasics {
  padding_scheme?: string[]
  tls: iTls
}
// mieru has no TLS: it encrypts on its own, keyed by each user's password.
// One listener runs one transport; TCP and UDP on the same port are two
// inbounds. traffic_pattern is mieru's base64 protobuf, which a client has to
// carry too, so the panel passes it on to every generated client config.
export interface Mieru extends InboundBasics {
  transport?: "TCP" | "UDP"
  traffic_pattern?: string
  /** @deprecated Mieru 3.41 always requires a user hint. */
  user_hint_is_mandatory?: boolean
}
export interface TUIC extends InboundBasics, QuicFields {
  congestion_control: ""|"cubic"|"new_reno"|"bbr"
  auth_timeout?: string
  zero_rtt_handshake?: boolean
  heartbeat?: string
}
export interface Hysteria2 extends InboundBasics, QuicFields {
  up_mbps?: number
  down_mbps?: number
  obfs?: Hysteria2Obfs
  ignore_client_bandwidth?: boolean
  masquerade?: string | {
    type: string
    directory?: string
    url?: string
    rewrite_host?: boolean
    status_code?: number
    headers?: Headers[]
    content?: string
  }
  brutal_debug?: boolean
  bbr_profile?: BBRProfile
  // The server half of NAT traversal: this inbound registers its
  // STUN-discovered addresses with the realm named here, which is what a
  // hysteria-realm service under Services provides.
  realm?: Hysteria2Realm
}
export interface Tun extends InboundBasics, UdpNatFields {
  interface_name?: string
  address?: string[]
  mtu?: number
  udp_timeout?: string
  stack?: string
  // hijack, the default, now also sets the platform's interface DNS and
  // installs platform-level hijacking; native leaves both alone.
  dns_mode?: 'disabled' | 'native' | 'hijack'
  dns_address?: string[]
  include_mac_address?: string[]
  exclude_mac_address?: string[]
  auto_route?: boolean
  strict_route?: boolean
  auto_redirect?: boolean
  exclude_mptcp?: boolean
  auto_redirect_iproute2_fallback_rule_index?: number
  // auto_redirect_input_mark?: string
  // auto_redirect_output_mark?: string
  route_address?: string[]
  route_exclude_address?: string[]
  // include_interface?: string[]
  // exclude_interface?: string[]
  // include_uid?: string[]
  // include_uid_range?: string[]
  // exclude_uid?: number[]
  // exclude_uid_range?: string[]
  // include_android_user?: number[]
  // include_package?: string[]
  // exclude_package?: string[]
}
export interface SnellUser {
  name?: string
  userkey: string
}
// Snell picks its extra options from the version: v5 carries obfs, v6 a mode.
//
// Only v6 has a generated client config: sing-box's snell outbound speaks 4 and
// 6 while the inbound speaks 5 and 6, so a v5 listener is reachable by Surge,
// configured by hand, and by nothing the panel can write (see util.snellOut).
export interface Snell extends InboundBasics {
  version: 5 | 6
  psk: string
  users?: SnellUser[]
  obfs_mode?: 'none' | 'http' | 'tls'
  mode?: 'default' | 'unshaped' | 'unsafe-raw'
}
export interface Cloudflared extends InboundBasics {
  token: string
  ha_connections?: number
  protocol?: 'auto' | 'quic' | 'http2' | 'h2mux'
  post_quantum?: boolean
  edge_ip_version?: 0 | 4 | 6
  datagram_version?: 'v2' | 'v3'
  grace_period?: string
  region?: string
}
export interface Redirect extends InboundBasics {}
// OpenVPN does not run inside sing-box: the panel drives an external
// `openvpn` process per inbound (certificates, server.conf, watchdog are all
// the backend's job). Its subscriber-facing config is a generated .ovpn
// profile served under /sub/pritunl/..., never a sing-box outbound — which is
// why it carries no out_json and must stay out of the client-config system.
export interface Openvpn extends InboundBasics {
  proto?: 'udp' | 'tcp'
  dev?: 'tun'
  cipher?: string
  auth?: string
  pool?: string
  max_clients?: number
  // Operator's note for the node. Published in the .ovpn as the Organization
  // the Pritunl client shows; never used by the server.
  description?: string
}
// Only tproxy carries these: RedirectInboundOptions is ListenOptions and
// nothing else.
export interface TProxy extends InboundBasics, UdpNatFields {
  network?: "udp" | "tcp"
}

// Create interfaces dynamically based on InTypes keys
type InterfaceMap = {
  direct: Direct
  mixed: Mixed
  socks: SOCKS
  http: HTTP
  shadowsocks: Shadowsocks
  snell: Snell
  vmess: VMess
  trojan: Trojan
  naive: Naive
  hysteria: Hysteria
  shadowtls: ShadowTLS
  tuic: TUIC
  hysteria2: Hysteria2
  vless: VLESS
  anytls: AnyTls
  mieru: Mieru
  tun: Tun
  redirect: Redirect
  tproxy: TProxy
  cloudflared: Cloudflared
  openvpn: Openvpn
}

// Create union type from InterfaceMap
export type Inbound = InterfaceMap[keyof InterfaceMap]

// Create defaultValues object dynamically
const defaultValues: Record<InType, Inbound> = {
  direct: <Direct>{ type: InTypes.Direct },
  mixed: <Mixed>{ type: InTypes.Mixed },
  socks: <SOCKS>{ type: InTypes.SOCKS },
  http: <HTTP>{ type: InTypes.HTTP, tls_id: 0 },
  shadowsocks: <Shadowsocks>{ type: InTypes.Shadowsocks, method: 'none' },
  snell: <Snell>{ type: InTypes.Snell, version: 6 },
  vmess: <VMess>{ type: InTypes.VMess, tls_id: 0, transport: {} },
  trojan: <Trojan>{ type: InTypes.Trojan, tls_id: 0, transport: {} },
  naive: <Naive>{ type: InTypes.Naive, tls_id: 0 },
  hysteria: <Hysteria>{ type: InTypes.Hysteria, up_mbps: 100, down_mbps: 100, tls_id: 0 },
  shadowtls: <ShadowTLS>{ type: InTypes.ShadowTLS, version: 3, handshake: { server_port: 443 }, handshake_for_server_name: {} },
  tuic: <TUIC>{ type: InTypes.TUIC, congestion_control: "cubic", tls_id: 0 },
  hysteria2: <Hysteria2>{ type: InTypes.Hysteria2, tls_id: 0 },
  vless: <VLESS>{ type: InTypes.VLESS, tls_id: 0, transport: {} },
  // No padding_scheme: empty means the core default, which keeps following
  // the library. The form's Default / Random switch is where it changes.
  anytls: <AnyTls>{ type: InTypes.AnyTls, tls_id: 0 },
  mieru: <Mieru>{ type: InTypes.Mieru, transport: "TCP" },
  tun: <Tun>{ type: InTypes.Tun, mtu: 9000, stack: 'system' },
  redirect: <Redirect>{ type: InTypes.Redirect },
  tproxy: <TProxy>{ type: InTypes.TProxy },
  cloudflared: <Cloudflared>{ type: InTypes.Cloudflared, token: '' },
  openvpn: <Openvpn>{
    type: InTypes.Openvpn,
    listen: '0.0.0.0',
    proto: 'udp',
    dev: 'tun',
    cipher: 'AES-256-GCM',
    auth: 'SHA256',
    pool: '10.8.0.0/24',
    max_clients: 0,
    description: '',
  },
}

// Secrets sing-box requires on the inbound itself (as opposed to per-client
// credentials, which the client system fills in). They are generated whenever
// an inbound of that type is created so switching protocol never leaves an
// inbound that cannot start.
function generateSecrets(inbound: any) {
  switch (inbound.type) {
    case InTypes.Snell:
      // sing-box requires a psk of 12-255 bytes.
      if (!inbound.psk) inbound.psk = RandomUtil.randomSeq(32)
      break
    case InTypes.ShadowTLS:
      // Only v2 carries an inbound-level password; v3 uses users.
      if (inbound.version === 2 && !inbound.password) inbound.password = RandomUtil.randomSeq(16)
      break
  }
}

export function createInbound<T extends Inbound>(type: InType,json?: Partial<T>): Inbound {
  // Deep copy: a shallow spread hands every new inbound the very same nested
  // objects (handshake, transport), so filling in one form
  // rewrites the defaults the next one starts from. The clone is annotated
  // because spreading JSON.parse's `any` would make the literal `any` too and
  // stop TypeScript from checking it.
  const base: Inbound = JSON.parse(JSON.stringify(defaultValues[type] ?? {}))
  const defaultObject: Inbound = { ...base, ...(json ?? {}) }
  generateSecrets(defaultObject)
  return defaultObject
}
