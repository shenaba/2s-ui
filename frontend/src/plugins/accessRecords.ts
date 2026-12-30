export interface AccessRecord {
  time: number
  user: string
  node: string
  domain: string
  inbound: string
  outbound: string
  network: 'tcp' | 'udp' | ''
  source: 'routed' | 'observed' | 'inferred' | 'unpaired'
}

export interface AccessPage {
  disabled?: boolean
  items: AccessRecord[]
  total: number
  hiddenHealthChecks?: number
  page: number
  limit: number
  maxPage?: number
  users: string[]
  nodes: string[]
  outbounds: string[]
  unavailable: string[]
  oldest: number
  truncated: boolean
}

const durations = { quarterHour: 900, hour: 3600, day: 86400 }
export type Range = keyof typeof durations | 'custom'

export const defaultProbeFilters = { hideHealthChecks: false, probeHost: 'www.gstatic.com' }

// An exact DNS name only. Reject pasted URLs before they reach a GET request.
export function healthCheckParams({ hideHealthChecks, probeHost }: typeof defaultProbeFilters) {
  if (!hideHealthChecks) return {}
  if (probeHost.length > 253) return
  const labels = probeHost.split('.')
  if (labels.length < 2 || !/[a-z]/i.test(labels[labels.length - 1])) return
  if (!labels.every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label))) return
  return { hideHealthChecks: '1', probeHost: probeHost.toLowerCase() }
}

export function timeBounds(range: Range, now: number, start: number, end: number) {
  if (range !== 'custom') return { from: now - durations[range], to: now }
  // The picker shows minutes. Both API bounds are inclusive Unix seconds.
  const from = Math.floor(start / 60) * 60
  const to = Math.floor(end / 60) * 60 + 59
  if (from > 0 && from <= to) return { from, to }
}

// Permit partial host names and masked IP prefixes. A pasted URL can carry
// credentials or a private path and must never become a GET parameter.
export function isTarget(value: string): boolean {
  return /^[\p{L}\p{M}\p{N}_.-]+$/u.test(value)
    || /^[\d.]+(?:\/24)?$/.test(value)
    || /^[a-f\d:.]+(?:\/48)?$/i.test(value)
}

export function pageCount(result: AccessPage): number {
  const pages = Math.max(1, Math.ceil(result.total / result.limit))
  // Multi-node queries can only page through a bounded merge.
  return result.maxPage && result.maxPage > 0 ? Math.min(pages, result.maxPage) : pages
}
