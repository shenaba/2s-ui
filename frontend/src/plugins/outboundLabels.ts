export const maxLabelLength = 64

export function displayOutbound(tag: string, labels: ReadonlyMap<string, string>) {
  const label = labels.get(tag)
  return label ? `${label} (${tag})` : tag
}

// localStorage is shared by panels on the same origin. Capture the panel and
// login once so switching accounts in another tab cannot redirect an edit.
export function outboundLabelStore(panel: string, browser: Pick<Window, 'localStorage'> = window) {
  let key: string
  try {
    key = '2sui-outbound-labels:' + JSON.stringify([panel, browser.localStorage.getItem('2sui-user')])
  } catch {
    return
  }

  const read = () => {
    const labels = new Map<string, string>()
    try {
      const raw = JSON.parse(browser.localStorage.getItem(key) ?? '{}')
      if (raw && typeof raw === 'object' && !Array.isArray(raw)) {
        for (const [tag, label] of Object.entries(raw)) {
          if (tag && typeof label === 'string' && label.trim() && label.length <= maxLabelLength) {
            labels.set(tag, label.trim())
          }
        }
      }
    } catch { /* Unavailable or malformed preferences leave the original tags visible. */ }
    return labels
  }

  const save = (tag: string, value: string) => {
    const label = value.trim()
    if (!tag || label.length > maxLabelLength) return
    const next = read()
    if (label && label !== tag) next.set(tag, label)
    else next.delete(tag)
    try {
      if (next.size) browser.localStorage.setItem(key, JSON.stringify(Object.fromEntries(next)))
      else browser.localStorage.removeItem(key)
      return next
    } catch {
      return
    }
  }

  return { read, save }
}
