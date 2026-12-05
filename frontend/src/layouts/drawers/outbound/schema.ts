// The core owns the option schema. This module only interprets it for the UI.
export type Schema = {
  $ref?: string; $defs?: Record<string, Schema>; type?: string; const?: any; enum?: any[]
  properties?: Record<string, Schema>; required?: string[]; items?: Schema
  additionalProperties?: boolean | Schema; oneOf?: Schema[]; anyOf?: Schema[]
  minimum?: number; maximum?: number; pattern?: string; examples?: any[]
  'x-tag-reference'?: string; deprecated?: boolean
}
export const objectValue = (v: any): v is Record<string, any> => v !== null && typeof v === 'object' && !Array.isArray(v)
export const own = (o: object, k: string) => Object.hasOwn(o, k)
export function resolve(root: Schema, node: Schema, seen = new Set<string>()): Schema {
  const ref = node.$ref
  if (!ref?.startsWith('#/$defs/') || seen.has(ref)) return node
  const target = root.$defs?.[ref.slice(8).replace(/~1/g, '/').replace(/~0/g, '~')]
  if (!target) return node
  seen.add(ref)
  return resolve(root, target, seen)
}
export function alternatives(root: Schema, node: Schema): Schema[] {
  const n = resolve(root, node)
  return n.oneOf ?? n.anyOf ?? []
}
export function catalog(root: Schema): Record<string, Schema[]> {
  const types: Record<string, Schema[]> = Object.create(null)
  function visit(n: Schema, depth: number) {
    if (depth > 20) throw new Error('Recursive outbound type schema')
    n = resolve(root, n)
    const variants = alternatives(root, n)
    if (variants.length) { variants.forEach(v => visit(v, depth + 1)); return }
    const type = n.properties?.type?.const
    if (typeof type === 'string') (types[type] ??= []).push(n)
  }
  visit(root, 0)
  return types
}
// Match the existing JSON shape, not a coerced copy. Required values may be
// missing in an unfinished form, so use a separate strict check before saving.
export function matches(root: Schema, node: Schema, v: any): boolean {
  const n = resolve(root, node)
  const options = alternatives(root, n)
  if (options.length) return options.some(x => matches(root, x, v))
  if (own(n, 'const') && v !== n.const) return false
  if (n.enum && !n.enum.includes(v)) return false
  switch (n.type) {
    case 'object': return objectValue(v) && Object.entries(n.properties ?? {}).every(([k, p]) => !own(p, 'const') || v[k] === p.const) && Object.entries(v).every(([k, x]) => {
      const p = own(n.properties ?? {}, k) ? n.properties![k] : undefined
      return p ? matches(root, p, x) : typeof n.additionalProperties === 'object' ? matches(root, n.additionalProperties, x) : n.additionalProperties !== false
    })
    case 'array': return Array.isArray(v) && (!n.items || v.every(x => matches(root, n.items!, x)))
    case 'integer': return typeof v === 'number' && Number.isSafeInteger(v)
    case 'number': return typeof v === 'number' && Number.isFinite(v)
    case 'string': return typeof v === 'string'
    case 'boolean': return typeof v === 'boolean'
    default: return true
  }
}
export function choose(root: Schema, options: Schema[], value: any): number {
  const exact = options.findIndex(n => matches(root, n, value))
  if (exact >= 0) return exact
  // Existing objects may contain legacy fields omitted from the schema. Prefer
  // their discriminator even if other fields need attention.
  if (objectValue(value)) {
    const index = options.findIndex(option => {
      const p = resolve(root, option).properties ?? {}
      const constants = Object.entries(p).filter(([, n]) => own(n, 'const'))
      return constants.length > 0 && constants.every(([k, n]) => value[k] === n.const)
    })
    if (index >= 0) return index
    const object = options.findIndex(n => resolve(root, n).type === 'object')
    if (object >= 0) return object
  }
  if (Array.isArray(value)) {
    const array = options.findIndex(n => resolve(root, n).type === 'array')
    if (array >= 0) return array
  }
  return 0
}
export function initial(root: Schema, node: Schema): any {
  const n = resolve(root, node)
  if (own(n, 'const')) return n.const
  const options = alternatives(root, n)
  if (options.length) return initial(root, options[0]!)
  if (n.enum?.length) return n.enum[0]
  switch (n.type) {
    case 'object': return Object.fromEntries(Object.entries(n.properties ?? {}).filter(([, p]) => own(p, 'const')).map(([k, p]) => [k, p.const]))
    case 'array': return []
    case 'boolean': return false
    case 'number': case 'integer': return n.minimum ?? 0
    default: return ''
  }
}
// Explicit variant change: retain common compatible fields, replace constants,
// never copy fields which belong to a different variant.
export function switchVariant(root: Schema, node: Schema, value: any): any {
  const n = resolve(root, node)
  if (n.type === 'object' && objectValue(value)) {
    return { ...Object.fromEntries(Object.entries(value).filter(([k, v]) => {
      const p = own(n.properties ?? {}, k) ? n.properties![k] : undefined
      return p && !own(p, 'const') && matches(root, p, v)
    })), ...initial(root, n) }
  }
  if (n.type === 'object' && typeof value === 'boolean' && n.properties?.enabled?.type === 'boolean') return { ...initial(root, n), enabled: value }
  if (n.type === 'boolean' && objectValue(value) && typeof value.enabled === 'boolean') return value.enabled
  if (matches(root, n, value)) return value
  if (n.type === 'array' && n.items && matches(root, n.items, value)) return [value]
  if (Array.isArray(value) && value.length === 1 && matches(root, n, value[0])) return value[0]
  return initial(root, n)
}
export function variantLabel(root: Schema, node: Schema): string {
  const n = resolve(root, node)
  const constants = Object.entries(n.properties ?? {}).filter(([k, p]) => own(p, 'const') && k !== 'type')
  if (constants.length) return constants.map(([k, p]) => `${k}: ${p.const}`).join(', ')
  if (n.properties?.type && own(n.properties.type, 'const')) return String(n.properties.type.const)
  if (own(n, 'const')) return String(n.const)
  if (n.type === 'array' && n.items) return `List (${variantLabel(root, n.items)})`
  return n.type ?? (n.anyOf ? 'Multiple formats' : 'JSON')
}
// UI checks for visibly malformed values; the embedded core still validates
// the actual configuration and dependencies. Unknown stored fields are kept.
export function issue(root: Schema, node: Schema, value: any, path = ''): string | undefined {
  const n = resolve(root, node), label = path || 'Outbound'
  if (value === undefined) return undefined
  const options = alternatives(root, n)
  if (options.length) {
    const good = options.some(p => !issue(root, p, value, path))
    return good ? undefined : `${label}: invalid variant or value`
  }
  if (own(n, 'const') && n.const !== value) return `${label}: expected ${n.const}`
  if (n.enum && !n.enum.includes(value)) return `${label}: invalid choice`
  if (n.type === 'object') {
    if (!objectValue(value)) return `${label}: expected object`
    for (const k of n.required ?? []) if (!own(value, k)) return `${label}.${k}: required`
    for (const [k, v] of Object.entries(value)) {
      const p = (own(n.properties ?? {}, k) ? n.properties![k] : undefined) ?? (typeof n.additionalProperties === 'object' ? n.additionalProperties : undefined)
      // Do not silently drop deprecated options omitted from schema; core decides.
      if (p) { const e = issue(root, p, v, path ? `${path}.${k}` : k); if (e) return e }
    }
  } else if (n.type === 'array') {
    if (!Array.isArray(value)) return `${label}: expected list`
    if (n.items) for (let i = 0; i < value.length; i++) { const e = issue(root, n.items, value[i], `${label}[${i}]`); if (e) return e }
  } else {
    if (!matches(root, n, value)) return `${label}: invalid ${n.type ?? 'value'}`
    if (typeof value === 'number' && ((n.minimum !== undefined && value < n.minimum) || (n.maximum !== undefined && value > n.maximum))) return `${label}: number out of range`
    if (typeof value === 'string' && n.pattern && !new RegExp(n.pattern).test(value)) return `${label}: invalid format`
  }
}
