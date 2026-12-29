type Fields = Record<string, unknown>
const isObject = (value: unknown): value is Fields =>
  !!value && typeof value === 'object' && !Array.isArray(value)

// The panel owns these identifiers. Inbound counters are maintained by jobs
// and have their own reset action, independent of a form save.
const identity = ['id', 'stamp', 'node_id', 'panel_uid', 'remote_uid']
const inboundFields = [...identity, 'up', 'down', 'nextReset', 'users', 'require_clients']

export function formJson(source: object, kind: 'inbound' | 'entity' | 'dns' | 'rule') {
  const current: Fields = JSON.parse(JSON.stringify(source))
  const reserved = kind === 'inbound' ? inboundFields : identity
  const shown = Object.fromEntries(Object.entries(current).filter(([key]) => !reserved.includes(key)))
  return {
    text: JSON.stringify(shown, null, 2),
    parse(text: string): Fields | string {
      let data: unknown
      try { data = JSON.parse(text) }
      catch { return 'error.invalidJsonObject' }
      if (!isObject(data)) return 'error.invalidJsonObject'
      if (kind === 'rule') {
        if (data.type !== undefined && data.type !== 'default' && data.type !== 'logical') return 'error.invalidData'
        if (data.action != null && typeof data.action !== 'string') return 'error.invalidData'
        if (data.type === 'logical' && data.rules !== undefined &&
          (!Array.isArray(data.rules) || !data.rules.every(isObject))) return 'error.invalidData'
      } else {
        if (data.type !== current.type) return 'error.typeLocked'
        if (kind !== 'dns' && (typeof data.tag !== 'string' || !data.tag.trim())) return 'error.tagRequired'
        if (kind === 'inbound' && ((data.addrs != null && !Array.isArray(data.addrs)) ||
          (data.out_json != null && !isObject(data.out_json)))) return 'error.invalidData'
      }
      for (const key of reserved) {
        if (Object.hasOwn(current, key)) data[key] = current[key]
        else delete data[key]
      }
      return data
    },
  }
}
