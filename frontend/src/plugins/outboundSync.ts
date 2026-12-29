import type { Node } from '../types/node.ts'
import type { Outbound } from '../types/outbounds.ts'

type Target = Pick<Node, 'id' | 'name' | 'enable' | 'baseUrl' | 'webPath' | 'insecure' | 'certPin' | 'tokenSet'>
export type Policy = Pick<Outbound, 'id' | 'tag' | 'type'>
export type Task = {
  node: Target
  policy: Policy
  includeRules: boolean
  state: 'pending' | 'waiting' | 'applying' | 'changed' | 'unchanged' | 'failed' | 'skipped' | 'stale'
  error?: string
}

export const canApply = (n: Target) => n.enable && n.tokenSet !== false &&
  n.baseUrl.toLowerCase().startsWith('https://') && (!n.insecure || !!n.certPin?.trim())

// Take only the fields needed to identify the reviewed selections. In particular
// keep outbound options and node tokens out of the queue and the request.
function target(n: Target): Target {
  const { id, name, enable, baseUrl, webPath, insecure, certPin, tokenSet } = n
  return { id, name, enable, baseUrl, webPath, insecure, certPin, tokenSet }
}

export function planSync(nodes: Target[], policies: Policy[], withRules: number[]): Task[] {
  return nodes.filter(canApply).flatMap(n => policies
    .filter(p => p.type === 'http' || p.type === 'socks')
    .map(({ id, tag, type }): Task => ({
      node: target(n), policy: { id, tag, type }, includeRules: withRules.includes(id), state: 'pending',
    })))
}

export function stillSelected(task: Task, nodes: Target[], policies: Policy[]) {
  const n = nodes.find(node => node.id === task.node.id)
  const { id, tag, type } = task.policy
  return !!n && canApply(n) && JSON.stringify(target(n)) === JSON.stringify(task.node) &&
    policies.some(p => p.id === id && p.tag === tag && p.type === type)
}

export const unfinished = (task: Task) => ['pending', 'failed', 'skipped'].includes(task.state)
export const staggerSeconds = 3

interface Runner {
  current: (task: Task) => boolean
  stopped: () => boolean
  wait: () => Promise<void>
  send: (data: { nodeId: number; outboundId: number; includeRules: string }) =>
    Promise<{ success: boolean; msg: string; obj: { changed?: boolean } | null }>
}

// A save can complete before the remote core finishes restarting. Stagger
// subsequent writes, including after an ambiguous failure such as a timeout.
export async function runSync(tasks: Task[], runner: Runner) {
  let pause = false
  for (const task of tasks.filter(unfinished)) {
    if (pause && !runner.stopped()) {
      task.state = 'waiting'
      await runner.wait()
      pause = false
    }
    if (runner.stopped()) {
      task.state = 'skipped'
      continue
    }
    if (!runner.current(task)) {
      task.state = 'stale'
      continue
    }
    task.state = 'applying'
    task.error = undefined
    pause = true
    try {
      const reply = await runner.send({
        nodeId: task.node.id, outboundId: task.policy.id, includeRules: String(task.includeRules),
      })
      if (reply.success && typeof reply.obj?.changed === 'boolean') {
        pause = reply.obj.changed
        task.state = pause ? 'changed' : 'unchanged'
      } else {
        task.state = 'failed'
        task.error = reply.msg
      }
    } catch {
      task.state = 'failed'
    }
  }
}
