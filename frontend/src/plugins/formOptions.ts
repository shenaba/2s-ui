// Presence controls a field's visibility. An empty editor can stay open without
// serialising a placeholder, and existing values such as 0 survive a round trip.
export type FormOption = {
  key: string
  label: string
  when?: boolean
  flag?: boolean
  initial?: string | number | (() => object)
  clear?: string[]
}

export function optionEnabled(data: Record<string, unknown>, field: FormOption): boolean {
  // A saved dependent on its own must still be removable from the menu.
  if (field.clear?.some(key => key in data)) return true
  return field.flag ? data[field.key] === true : field.key in data
}

export function setOption(data: Record<string, unknown>, field: Omit<FormOption, 'label'>, enabled: boolean) {
  if (enabled) {
    if (field.flag) data[field.key] = true
    else if (!(field.key in data)) {
      data[field.key] = typeof field.initial === 'function' ? field.initial() : field.initial
    }
  } else {
    delete data[field.key]
    for (const key of field.clear ?? []) delete data[key]
  }
}

export const tunRedirectFields = ['exclude_mptcp', 'auto_redirect_iproute2_fallback_rule_index']
export const tunRouteFields = ['auto_redirect', 'strict_route', ...tunRedirectFields, 'route_address', 'route_exclude_address']
