// Both drawers put match conditions in rules[] even for a simple rule.
// Everything else at the top level belongs to its action. Seed the save
// from the original options, then let the inputs override or clear them.
export function ruleOptions(original: Record<string, unknown>, action: string) {
  if (original.action !== action) return {}
  return Object.fromEntries(Object.entries(original).filter(([key]) =>
    !['type', 'mode', 'rules', 'invert', 'action'].includes(key)))
}

// The two rule forms use a single condition row for a simple rule. Split
// action fields from conditions on both open and JSON apply.
export function ruleForm(data: Record<string, unknown>, actionKeys: string[]) {
  const action = data.action || 'route'
  if (data.type === 'logical') {
    const rules = Array.isArray(data.rules) && data.rules.length ? data.rules : [{}]
    return { ...data, action, mode: data.mode || 'and', rules }
  }
  const entries = Object.entries(data).filter(([key]) => key !== 'type')
  const conditions = entries.filter(([key]) => !actionKeys.includes(key))
  const options = entries.filter(([key]) => actionKeys.includes(key))
  return { ...Object.fromEntries(options), action, type: 'simple', mode: 'and', rules: [Object.fromEntries(conditions)] }
}

// sing-box accepts a scalar for a one-element list. Normalize for display
// only, so opening an imported rule does not rewrite its JSON.
export function asList<T>(value: T | T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : value == null ? [] : [value]
}

// Named DNS record types are upper case. Numeric types are JSON numbers.
export function queryTypes(values: (string | number)[]) {
  const types = values.map(value => String(value).trim()).filter(Boolean)
    .map(value => /^\d+$/.test(value) ? Number(value) : value.toUpperCase())
  return [...new Set(types)]
}
