// The JSON subscription template's Direct / Block rule selectors.
//
// Each selector used to put every set it held into one rule, so a rule
// mixing geosite-* and geoip-* sets sat wherever the selector was first
// filled in. sing-box takes the first rule that matches, and on a client
// whose connections carry both the address and a sniffed domain, a
// geoip-cn set in the Direct rule then won over a domain set further down:
// an ad domain hosted in China went direct instead of being blocked, and a
// download host that resolves into China went direct while the rest of the
// app went through the proxy. Each selector now owns up to two rules -- its
// domain sets, and its IP sets -- and the IP rules come after every other
// rule, so a domain decision is always taken first.

export interface RouteRule {
  action?: string
  outbound?: string
  rule_set?: string[]
  [key: string]: unknown
}

// 'proxy' has no selector on this page any more, but a template saved by an
// older panel can still hold its rule, which is ordered the same way.
export type RuleCategory = 'proxy' | 'direct' | 'block'

const categories: RuleCategory[] = ['proxy', 'direct', 'block']

// Only the catalog's geoip-* sets are known to hold addresses. A custom set
// could hold either, and stays with the domain sets.
export const isIpRuleSet = (tag: string): boolean => tag.startsWith('geoip-')

// A rule the selectors own: nothing but its sets and where they lead. A rule
// with anything else in it was written in the editor and is left alone.
const isCategoryRule = (r: RouteRule, category: RuleCategory): boolean => {
  if (r == null || typeof r != 'object' || !Array.isArray(r.rule_set)) return false
  const keys = Object.keys(r)
  if (category === 'block') {
    return r.action === 'reject' && keys.every((k) => k === 'rule_set' || k === 'action')
  }
  return r.outbound === category &&
    (r.action === undefined || r.action === 'route') &&
    keys.every((k) => k === 'rule_set' || k === 'action' || k === 'outbound')
}

const isAnyCategoryRule = (r: RouteRule): boolean => categories.some((c) => isCategoryRule(r, c))

const isIpOnly = (sets: string[]): boolean => sets.length > 0 && sets.every(isIpRuleSet)

const isIpCategoryRule = (r: RouteRule): boolean => isAnyCategoryRule(r) && isIpOnly(r.rule_set!)

// Every selector IP rule moves after all the others; everything else keeps
// the order it was in, hand-written rules included.
export const moveIpRulesLast = (rules: RouteRule[]): RouteRule[] => [
  ...rules.filter((r) => !isIpCategoryRule(r)),
  ...rules.filter(isIpCategoryRule),
]

// The sets a selector shows: those of every rule it owns, in order.
export const categoryRuleSets = (rules: RouteRule[] | undefined, category: RuleCategory): string[] => {
  const tags: string[] = []
  for (const r of rules ?? []) {
    if (!isCategoryRule(r, category)) continue
    for (const tag of r.rule_set!) if (!tags.includes(tag)) tags.push(tag)
  }
  return tags
}

const categoryRule = (category: RuleCategory, sets: string[]): RouteRule =>
  category === 'block'
    ? { rule_set: sets, action: 'reject' }
    : { rule_set: sets, action: 'route', outbound: category }

// setCategoryRuleSets gives a selector these sets: its domain rule takes the
// place of the one it had (or goes at the end), its IP rule goes after every
// other rule.
export const setCategoryRuleSets = (rules: RouteRule[] | undefined, category: RuleCategory, tags: string[]): RouteRule[] => {
  const domainSets = tags.filter((t) => !isIpRuleSet(t))
  const ipSets = tags.filter(isIpRuleSet)
  const result: RouteRule[] = []
  let domainPlaced = false
  for (const r of rules ?? []) {
    if (!isCategoryRule(r, category)) {
      result.push(r)
      continue
    }
    if (!isIpOnly(r.rule_set!) && !domainPlaced) {
      domainPlaced = true
      if (domainSets.length > 0) result.push(categoryRule(category, domainSets))
    }
    // Any other rule of this selector is replaced by the two below.
  }
  if (!domainPlaced && domainSets.length > 0) result.push(categoryRule(category, domainSets))
  if (ipSets.length > 0) result.push(categoryRule(category, ipSets))
  return moveIpRulesLast(result)
}

// normalizeRouteRules brings a template saved before the split into this
// order: a selector rule holding both kinds of set becomes two.
export const normalizeRouteRules = (rules: RouteRule[]): RouteRule[] => {
  const result: RouteRule[] = []
  for (const r of rules) {
    if (isAnyCategoryRule(r)) {
      const domainSets = r.rule_set!.filter((t) => !isIpRuleSet(t))
      const ipSets = r.rule_set!.filter(isIpRuleSet)
      if (domainSets.length > 0 && ipSets.length > 0) {
        result.push({ ...r, rule_set: domainSets }, { ...r, rule_set: ipSets })
        continue
      }
    }
    result.push(r)
  }
  return moveIpRulesLast(result)
}
