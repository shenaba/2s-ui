// Following the panel through a restart that may move it: a settings save that
// changes the port, path or certificate, or a restored backup, which brings
// its own (upstream #1374).

// Where the web server answers after a restore, as api/importdb reports it.
export interface PanelAddress {
  // The operator's override of the public address; wins when set (a proxy,
  // a NAT port, a CDN), since nothing else here can know it.
  uri: string
  // Empty means whatever host the page was reached on.
  domain: string
  port: number
  path: string
  tls: boolean
}

// What api/importdb answers with on success.
export interface ImportResult {
  // Cert/key settings the import emptied because this server cannot load them.
  clearedTls: string[]
  removedHostOptions?: string[] | null
  panel?: PanelAddress
  panelMoved?: boolean
}

export const sleep = (ms: number) => new Promise(resolve => setTimeout(resolve, ms))

// buildPanelURL is the panel's own address: the page's host and port stand in
// for unset ones, and a default port is left out.
export function buildPanelURL(host: string, port: string, isTLS: boolean, path: string): string {
  if (!host) host = window.location.hostname
  if (!port) port = window.location.port
  const protocol = isTLS ? 'https:' : 'http:'
  if (port === '' || (isTLS && port === '443') || (!isTLS && port === '80')) {
    port = ''
  } else {
    port = `:${port}`
  }
  // An IPv6 literal has to be bracketed in a URL.
  if (host.includes(':') && !host.startsWith('[')) host = `[${host}]`
  return `${protocol}//${host}${port}${path.startsWith('/') ? path : '/' + path}`
}

// panelURL is where a restored panel answers.
export function panelURL(addr: PanelAddress): string {
  if (addr.uri) return addr.uri
  return buildPanelURL(addr.domain, addr.port > 0 ? addr.port.toString() : '', addr.tls, addr.path)
}

// waitReachable resolves true once url answers at all, and false when it has
// not within budgetMs. A no-cors fetch, so it works across origins too (a
// restart that switches to HTTPS): an opaque response still means something is
// listening. Each attempt has its own timeout -- a silently dropped connection
// (a firewall change on the switch to HTTPS) would otherwise hang a fetch for
// the browser's own connect timeout, 90s and more.
export async function waitReachable(url: string, budgetMs = 30000, attemptMs = 2000): Promise<boolean> {
  const deadline = Date.now() + budgetMs
  while (Date.now() < deadline) {
    try {
      await fetch(url, { mode: 'no-cors', cache: 'no-store', signal: AbortSignal.timeout(attemptMs) })
      return true
    } catch {
      await sleep(800)
    }
  }
  return false
}
