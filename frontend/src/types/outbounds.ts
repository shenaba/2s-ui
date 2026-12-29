import type { oTls } from "./tls"
import type { oMultiplex } from "./multiplex"
import type { Transport } from "./transport"
import type { Dial } from "./dial"
import type { QuicFields } from './httpClient'
import type { BBRProfile, Hysteria2Obfs, Hysteria2Realm } from './hysteria2'

export const OutTypes = {
  Direct: 'direct',
  SOCKS: 'socks',
  HTTP: 'http',
  Shadowsocks: 'shadowsocks',
  Snell: 'snell',
  VMess: 'vmess',
  Trojan: 'trojan',
  Naive: 'naive',
  Hysteria: 'hysteria',
  VLESS: 'vless',
  ShadowTLS: 'shadowtls',
  TUIC: 'tuic',
  Hysteria2: 'hysteria2',
  AnyTls: 'anytls',
  Tor: 'tor',
  SSH: 'ssh',
  Selector: 'selector',
  URLTest: 'urltest',
  Bridge: 'bridge',
}

type OutType = typeof OutTypes[keyof typeof OutTypes]

interface OutboundBasics {
  id: number
  type: OutType
  tag: string
}

export interface WgPeer {
  server: string
  server_port: number
  public_key: string
  pre_shared_key?: string
  allowed_ips?: string[]
  reserved?: number[]
}

export interface Direct extends OutboundBasics, Dial {}

export interface SOCKS extends OutboundBasics, Dial {
  server: string
  server_port: number
  version?: "4" | "4a" | "5"
  username?: string
  password?: string
  network?: "udp" | "tcp"
  udp_over_tcp?: false | {
    enabled: true
    version?: number
  }
}

export interface HTTP extends OutboundBasics, Dial {
  server: string
  server_port: number
  username?: string
  password?: string
  path?: string
  headers?: {
    [key: string]: string
  }
  tls?: oTls
}

export interface Shadowsocks extends OutboundBasics, Dial {
  server: string
  server_port: number
  method: string
  password: string
  network?: "udp" | "tcp"
  udp_over_tcp?: false | {
    enabled: true
    version?: number
  }
  multiplex?: oMultiplex
  plugin?: string
  plugin_opts?: string
}

export interface VMESS extends OutboundBasics, Dial {
  server: string
  server_port: number
  uuid: string
  security?: string
  alter_id: 0
  global_padding?: boolean
  authenticated_length?: boolean
  network?: "udp" | "tcp"
  packet_encoding?: string
  tls?: oTls
  multiplex?: oMultiplex
  transport?: Transport
}

export interface Trojan extends OutboundBasics, Dial {
  server: string
  server_port: number
  password: string
  network?: "udp" | "tcp"
  tls?: oTls
  multiplex?: oMultiplex
  transport?: Transport
}

export interface Naive extends OutboundBasics, Dial {
  server: string
  server_port: number
  username?: string
  password?: string
  insecure_concurrency?: number
  extra_headers?: { [key: string]: string }
  udp_over_tcp?: false | { enabled?: boolean; version?: number }
  quic?: boolean
  quic_congestion_control?: "" | "bbr" | "bbr2" | "cubic" | "reno"
  tls: oTls
}

// The QUIC fields replace hysteria's own recv_window_conn, recv_window and
// disable_mtu_discovery, which sing-box still reads but has deprecated.
export interface Hysteria extends OutboundBasics, Dial, QuicFields {
  server: string
  server_port: number
  server_ports?: string[]
  hop_interval?: string
  up_mbps: number
  down_mbps: number
  obfs?: string
  auth_str?: string
  network?: "udp" | "tcp"
  tls: oTls
}

export interface ShadowTLS extends OutboundBasics, Dial {
  server: string
  server_port: number
  version: 1|2|3
  password?: string
  tls: oTls
}

export interface VLESS extends OutboundBasics, Dial {
  server: string
  server_port: number
  uuid: string
  flow?: string
  network?: "udp" | "tcp"
  packet_encoding?: string
  tls?: oTls
  multiplex?: oMultiplex
  transport?: Transport
}

export interface TUIC extends OutboundBasics, Dial, QuicFields {
  server: string
  server_port: number
  uuid: string
  password?: string
  congestion_control?: "cubic"|"new_reno"|"bbr"
  udp_relay_mode?: "native" | "quic"
  udp_over_stream?: boolean
  zero_rtt_handshake?: boolean
  heartbeat?: string
  network?: "udp" | "tcp"
  tls: oTls
}

export interface Hysteria2 extends OutboundBasics, Dial, QuicFields {
  // Absent when realm is set: sing-box refuses "realm conflicts with server,
  // server_port, and server_ports", and port hopping on top of that with
  // "realm and port hopping are mutually exclusive".
  server?: string
  server_port?: number
  server_ports?: string[]
  hop_interval?: string
  hop_interval_max?: string
  up_mbps?: number
  down_mbps?: number
  obfs?: Hysteria2Obfs
  password?: string
  network?: "udp" | "tcp"
  tls: oTls
  brutal_debug?: boolean
  bbr_profile?: BBRProfile
  // 1.14 parrots Chrome's QUIC handshake by default. Servers with an Ed25519
  // certificate fail it, because Chrome does not declare Ed25519 support.
  disable_chrome_parrot?: boolean
  // The client half of NAT traversal: ask the realm where the server is now,
  // then hole-punch, instead of dialling a fixed address.
  realm?: Hysteria2Realm
}

export interface AnyTls extends OutboundBasics, Dial {
  server: string
  server_port: number
  password: string
  idle_session_check_interval: string
  idle_session_timeout: string
  min_idle_session: number
  tls: oTls
}

export interface Tor extends OutboundBasics, Dial {
  executable_path?: string
  extra_args?: string[]
  data_directory: string
  torrc?: {
    [options: string]: string
  }
}

export interface SSH extends OutboundBasics, Dial  {
  server: string
  server_port?: number
  user?: string
  password?: string
  private_key?: string
  private_key_path?: string
  private_key_passphrase?: string
  host_key?: string[]
  host_key_algorithms?: string[]
  client_version?: string
  cipher?: string[]
  mac?: string[]
  kex_algorithm?: string[]
}

export interface Selector extends OutboundBasics {
  outbounds: string[]
  url?: string
  interval?: string
  tolerance?: number
  idle_timeout?: string
  interrupt_exist_connections?: boolean
}

export interface URLTest extends OutboundBasics {
  outbounds: string[]
  default?: string
  interrupt_exist_connections?: boolean
}

// Create interfaces dynamically based on OutTypes keys
type InterfaceMap = {
  [Key in keyof typeof OutTypes]: {
    type: string
    [otherProperties: string]: any // You can add other properties as needed
  }
}

// Create union type from InterfaceMap
export type Outbound = InterfaceMap[keyof InterfaceMap]

// Both the outbound editor and an inbound's client template feed sing-box TUIC.
export function hasTuicUdpConflict(type: string, options?: Record<string, unknown>) {
  return type === OutTypes.TUIC && options?.udp_over_stream === true && !!options.udp_relay_mode
}

// Create defaultValues object dynamically
const defaultValues: Record<OutType, Outbound> = {
  direct: { type: OutTypes.Direct },
  bridge: { type: OutTypes.Bridge },
  socks: { type: OutTypes.SOCKS, version: "5" },
  http: { type: OutTypes.HTTP, tls: {} },
  shadowsocks: { type: OutTypes.Shadowsocks, method: 'none', multiplex: {} },
  snell: { type: OutTypes.Snell, version: 6, psk: '' },
  vmess: { type: OutTypes.VMess, tls: {}, multiplex: {}, transport: {}, security: 'auto', global_padding: false },
  trojan: { type: OutTypes.Trojan, tls: {}, multiplex: {}, transport: {} },
  naive: { type: OutTypes.Naive, tls: { enabled: true } },
  hysteria: { type: OutTypes.Hysteria, up_mbps: 100, down_mbps: 100, tls: { enabled: true } },
  shadowtls: { type: OutTypes.ShadowTLS, version: 3, tls: { enabled: true } },
  vless: { type: OutTypes.VLESS, tls: {}, multiplex: {}, transport: {} },
  tuic: { type: OutTypes.TUIC, congestion_control: 'cubic', tls: { enabled: true } },
  hysteria2: { type: OutTypes.Hysteria2, tls: { enabled: true } },
  anytls: { type: OutTypes.AnyTls, tls: { enabled: true } },
  tor: { type: OutTypes.Tor, executable_path: './tor', data_directory: '$HOME/.cache/tor', torrc: { ClientOnly: '1' } },
  ssh: { type: OutTypes.SSH },
  selector: { type: OutTypes.Selector },
  urltest: { type: OutTypes.URLTest },
}

export function createOutbound<T extends Outbound>(type: string,json?: Partial<T>): Outbound {
  // Deep copy: a shallow spread hands every new outbound the very same nested
  // objects (tls, multiplex, transport, torrc), so filling in one form rewrites
  // the defaults the next one starts from. The clone is annotated because
  // spreading JSON.parse's `any` would make the literal `any` too and stop
  // TypeScript from checking it.
  const base: Outbound = JSON.parse(JSON.stringify(defaultValues[type] ?? {}))
  const defaultObject: Outbound = { ...base, ...(json || {}) }
  return defaultObject
}