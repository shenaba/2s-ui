// Both drawers put match conditions in rules[] even for a simple rule.
// Everything else at the top level belongs to its action. Seed the save
// from the original options, then let the inputs override or clear them.
export function ruleOptions(original: Record<string, unknown>, action: string) {
  if (original.action !== action) return {}
  return Object.fromEntries(Object.entries(original).filter(([key]) =>
    !['type', 'mode', 'rules', 'invert', 'action'].includes(key)))
}
