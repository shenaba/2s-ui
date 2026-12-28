import type { NodeState, NodeStatus } from '../types/node.ts'

// The controller probes every 5s. Allow four rounds for slow or skipped probes.
const MAX_AGE = 20
const percent = (v: number) => Number.isFinite(v) && v >= 0 && v <= 100 ? Math.round(v) + '%' : '—'

export function nodeSnapshot(enabled: boolean, snapshot: NodeStatus | undefined, now: number) {
  const status = enabled ? snapshot : undefined
  let state: NodeState | 'disabled' | 'pending' | 'stale' = 'pending'
  if (!enabled) state = 'disabled'
  else if (status) {
    const age = now - status.checkedAt
    state = !Number.isFinite(age) || Math.abs(age) > MAX_AGE ? 'stale' : status.state
  }

  // Keep timestamps and errors for the card, but never present old counters as live.
  const live = state === 'online' || state === 'core-stopped' ? status : undefined
  const mem = live?.mem
  const validMem = mem && Number.isFinite(mem.total) && mem.total > 0 &&
    Number.isFinite(mem.current) && mem.current >= 0 && mem.current <= mem.total
  return {
    status, state,
    latency: live && Number.isFinite(live.latency) && live.latency >= 0 ? live.latency : undefined,
    cpu: live ? percent(live.cpu) : '—',
    memory: validMem ? percent(mem.current / mem.total * 100) : '—',
    mem: validMem ? mem : undefined,
  }
}
