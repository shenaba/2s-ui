export interface Dial {
  detour?: string
  bind_interface?: string
  inet4_bind_address?: string
  inet6_bind_address?: string
  bind_address_no_port?: boolean
  routing_mark?: number
  reuse_addr?: boolean
  connect_timeout?: string
  tcp_fast_open?: boolean
  tcp_multi_path?: boolean
  udp_fragment?: boolean
  fallback_delay?: string
  domain_resolver?: string | any
  disable_tcp_keep_alive?: boolean
  tcp_keep_alive?: string
  tcp_keep_alive_interval?: string
}

// sing-box refuses tcp_fast_open on anytls outbounds: TFO creates a lazy
// connection that only establishes on first write, while the anytls handshake
// dereferences the remote address before that (upstream sing-box ef14c8ca0e,
// v1.12.10+). Keep the switch off anytls forms and drop stale values from older
// client configs; other protocols still support it.
export function supportsTcpFastOpen(protocol?: string) {
  return protocol !== 'anytls'
}

export function stripUnsupportedDialOptions(protocol: string | undefined, dial?: Record<string, any>) {
  if (!supportsTcpFastOpen(protocol) && dial) delete dial.tcp_fast_open
}