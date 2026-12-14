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
// rule that can still be reached, so a domain decision is always taken first.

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

// Keys of sing-box's rule actions (option/rule_action.go). A rule holding
// nothing else has no condition: it matches every connection that reaches it.
const actionKeys = new Set([
  'action', 'outbound', 'override_address', 'override_port', 'network_strategy',
  'network_type', 'fallback_network_type', 'fallback_delay',
  'udp_disable_domain_unmapping', 'udp_connect', 'udp_timeout',
  'tls_fragment', 'tls_fragment_fallback_delay', 'tls_record_fragment',
  'tls_spoof', 'tls_spoof_method', 'method', 'no_drop', 'sniffer', 'timeout',
  'strategy', 'server', 'disable_cache', 'disable_optimistic_cache',
  'rewrite_ttl', 'client_subnet', 'remove_client_subnet',
])

// The actions that end matching. sniff, resolve and route-options do not:
// matching goes on to the next rule.
const finalActions = new Set([undefined, 'route', 'reject', 'bypass', 'hijack-dns'])

// What sing-box builds no condition from: an empty value of any matcher
// (an empty list, an unset or false switch) adds nothing to the rule.
const isEmptyValue = (v: unknown): boolean =>
  v == null || v === false || v === '' || v === 0 || (Array.isArray(v) && v.length === 0)

// A catch-all: no condition and a final action, so no rule after it is ever
// reached -- an operator's own `{"action": "route", "outbound": "proxy"}`.
// sing-box matches a rule with no conditions before it looks at `invert`, so
// an inverted one catches everything too; `type: "default"` is just the
// default rule spelled out.
const isCatchAll = (r: RouteRule): boolean => {
  if (r == null || typeof r != 'object' || Array.isArray(r)) return false
  if (!finalActions.has(r.action)) return false
  if (r.type !== undefined && r.type !== '' && r.type !== 'default') return false
  return Object.entries(r).every(([k, v]) =>
    actionKeys.has(k) || k === 'invert' || k === 'type' || isEmptyValue(v))
}

// Every selector IP rule moves after all the others, but ahead of the first
// catch-all, behind which it would never match. Everything else keeps the
// order it was in, hand-written rules included.
export const moveIpRulesDown = (rules: RouteRule[]): RouteRule[] => {
  const ipRules = rules.filter(isIpCategoryRule)
  const others = rules.filter((r) => !isIpCategoryRule(r))
  let at = others.findIndex(isCatchAll)
  if (at < 0) at = others.length
  return [...others.slice(0, at), ...ipRules, ...others.slice(at)]
}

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
// place of the one it had (or goes at the end, ahead of a catch-all), its IP
// rule goes after every other rule that can still be reached.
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
  if (!domainPlaced && domainSets.length > 0) {
    // A selector filled in for the first time goes at the end, but ahead of
    // a catch-all, behind which it would never match.
    let at = result.findIndex(isCatchAll)
    if (at < 0) at = result.length
    result.splice(at, 0, categoryRule(category, domainSets))
  }
  if (ipSets.length > 0) result.push(categoryRule(category, ipSets))
  return moveIpRulesDown(result)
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
  return moveIpRulesDown(result)
}
