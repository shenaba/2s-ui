// Shapes hysteria2 carries on both sides of the connection, so the inbound and
// outbound types and their forms share one definition rather than two that
// drift.

// sing-box flattens the gecko-only sizes into the obfs object rather than
// nesting them, which is what its custom MarshalJSON does with GeckoOptions.
export interface Hysteria2Obfs {
  type: 'salamander' | 'gecko'
  password?: string
  min_packet_size?: number
  max_packet_size?: number
}

// UPnP / NAT-PMP mapping the client maintains on its own gateway while it holds
// a realm session.
export interface Hysteria2RealmPortMapping {
  enabled?: boolean
  timeout?: string
  lifetime?: string
}

// The rendezvous point for NAT traversal: a server behind NAT registers its
// STUN-discovered addresses with the realm, and a client asks the realm for
// them before hole-punching. This is the client half of the hysteria-realm
// service the panel can run under Services -- server_url points at one, and
// realm_id names the rendezvous both sides meet at.
//
// http_client and (on an inbound) stun_domain_resolver are left out: both are
// references to objects the protocol forms are not handed, so they would need
// tags threaded through the drawers first.
export interface Hysteria2Realm {
  server_url: string
  realm_id: string
  token?: string
  stun_servers?: string[]
  // 0 leaves it to sing-box; 4 and 6 restrict realm connections to one family
  // and are refused when they contradict the inbound's own listen address.
  ip_version?: 0 | 4 | 6
  port_mapping?: Hysteria2RealmPortMapping
}

export const bbrProfiles = ['standard', 'conservative', 'aggressive'] as const
export type BBRProfile = typeof bbrProfiles[number]

export function createHysteria2Realm(): Hysteria2Realm {
  return { server_url: '', realm_id: '' }
}

export interface HopOptions {
  [option: string]: unknown
  server_ports?: string | string[]
  hop_interval?: string
  hop_interval_max?: string
}

export function setPortHopping(data: HopOptions, enabled: boolean) {
  if (enabled) data.server_ports = []
  else {
    delete data.server_ports
    delete data.hop_interval
    delete data.hop_interval_max
  }
}

const units: Record<string, number> = {
  ns: 1e-9, us: 1e-6, 'µs': 1e-6, 'μs': 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600, d: 86400,
}

// sing-box accepts compound durations and fractional units. Reject partial
// parses so a typo cannot turn into a plausible but different interval.
export function durationSeconds(value?: string): number {
  if (value == null || value === '0') return 0
  if (typeof value !== 'string' || !value) return NaN
  const part = /(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h|d)/y
  let seconds = 0
  while (part.lastIndex < value.length) {
    const match = part.exec(value)
    if (!match) return NaN
    seconds += Number(match[1]) * units[match[2]]
  }
  return seconds
}

// sing-quic validates the hop pair when the client dials, not when its config
// loads, and only once a port range is set. An invalid combination therefore
// costs a subscriber every connection while this panel and its core stay
// quiet about it -- so the drawers refuse the save instead. Returns the i18n
// key of the rule that was broken, or null. Takes the client half of either
// protocol: a listener's out_json, or a hysteria/hysteria2 outbound.
export function checkHopInterval(o?: HopOptions): string | null {
  if (!o?.server_ports?.length) return null
  const min = durationSeconds(o.hop_interval)
  const max = durationSeconds(o.hop_interval_max)
  if (!Number.isFinite(min) || !Number.isFinite(max)) return 'types.hy.hopInvalid'
  if (max > 0 && min == 0) return 'types.hy.hopBothRequired'
  if (min > 0 && max > 0 && min > max) return 'types.hy.hopOrder'
  if ((min > 0 && min < 5) || (max > 0 && max < 5)) return 'types.hy.hopTooShort'
  return null
}
