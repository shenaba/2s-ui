// What a rule matches on, in short, for the tables of route and DNS rules. The
// options go by the names sing-box has for them, as in its docs and errors.

export interface Condition {
  key: string
  text: string
}

type AnyRule = Record<string, unknown>

// A rule may list thousands of domains.
const SHOWN = 3

// An option that is off or empty is no condition.
const isSet = (value: unknown): boolean =>
  value !== undefined && value !== null && value !== false && value !== '' && !(Array.isArray(value) && value.length == 0)

const valueText = (value: unknown): string => {
  if (value === true) return ''
  if (Array.isArray(value)) {
    const more = value.length - SHOWN
    return value.slice(0, SHOWN).map(valueText).join(', ') + (more > 0 ? ` +${more}` : '')
  }
  return typeof value == 'object' ? JSON.stringify(value) : String(value)
}

const conditionText = (c: Condition): string => c.text ? `${c.key}: ${c.text}` : c.key

const oneLine = (rule: AnyRule, actionKeys: string[]): string => {
  const text = rule.type == 'logical'
    ? '(' + subRules(rule).map(r => oneLine(r, actionKeys)).join(` ${rule.mode} `) + ')'
    : ruleConditions(rule, actionKeys).map(conditionText).join('; ')
  return rule.invert ? `!(${text})` : text
}

const subRules = (rule: AnyRule): AnyRule[] => Array.isArray(rule.rules) ? rule.rules.filter(r => r && typeof r === 'object') : []

// ruleConditions lists the conditions of a rule; for a logical one, its sub
// rules, one each. actionKeys are the options that belong to the action. An
// empty list means that the rule matches everything.
export function ruleConditions(rule: object, actionKeys: string[]): Condition[] {
  const fields = rule as AnyRule
  if (fields.type == 'logical') {
    return subRules(fields).map((r, i) => ({ key: i == 0 ? '' : String(fields.mode), text: oneLine(r, actionKeys) }))
  }
  return Object.keys(fields)
    .filter(key => key != 'type' && !actionKeys.includes(key) && isSet(fields[key]))
    .map(key => ({ key: key, text: valueText(fields[key]) }))
}
