// A list has no stable row IDs in the base-config API. Treat it as one value
// so concurrent deletes and reorders can never apply to a different rule.
type Fields = Record<string, unknown>
const object = (value: unknown): value is Fields =>
  typeof value === 'object' && value !== null && !Array.isArray(value)

export function sameConfig(a: unknown, b: unknown): boolean {
  if (a === b) return true
  if (Array.isArray(a) && Array.isArray(b)) {
    return a.length === b.length && a.every((v, i) => sameConfig(v, b[i]))
  }
  if (!object(a) || !object(b)) return false
  return [...new Set([...Object.keys(a), ...Object.keys(b)])].every(key => sameConfig(a[key], b[key]))
}

// before is the last common version. After a successful save it is the exact
// snapshot sent, even if the operator kept typing while the request was busy.
export function mergeEdits<T>(before: T, edited: T, stored: T, preferServer = false) {
  const conflicts: string[] = []
  function merge(base: unknown, local: unknown, remote: unknown, path: string): unknown {
    if (sameConfig(base, local)) return remote
    if (sameConfig(base, remote) || sameConfig(local, remote)) return local
    if (object(local) && object(remote) && (base === undefined || object(base))) {
      const pairs: [string, unknown][] = []
      for (const key of new Set([...Object.keys(remote), ...Object.keys(local)])) {
        const value = merge(base?.[key], local[key], remote[key], path ? path + '.' + key : key)
        if (value !== undefined) pairs.push([key, value])
      }
      return Object.fromEntries(pairs)
    }
    conflicts.push(path)
    return preferServer ? remote : local
  }
  return { merged: merge(before, edited, stored, '') as T, conflicts }
}
