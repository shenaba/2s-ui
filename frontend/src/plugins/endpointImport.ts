// Endpoint conversion adapted from s-ui v1.6.12 (frontend 5dd8081).
// Import data is parsed locally and never used as OpenVPN/wg-quick directives.
import { EpTypes } from '../types/endpoints.ts'

// One endpoint read out of an imported config, before it is saved. `notes`
// names what the import left out or could not carry over, so the operator
// sees it before saving rather than finding out from a tunnel that will not
// come up.
export interface ImportedEndpoint {
  endpoint: Record<string, unknown>
  notes: string[]
}

export const maxImportSize = 512 * 1024
const maxEndpoints = 50

export type ImportFormat = 'wireguard' | 'openvpn' | 'json'

// detectFormat tells the three accepted shapes apart by content, so a pasted
// config needs no format picked first: a wg-quick file has an [Interface]
// section, sing-box JSON starts with a brace or a bracket, and anything else
// is read as an .ovpn. The [Interface] test comes first, since that line
// starts with a bracket too.
export function detectFormat(text: string): ImportFormat {
  if (/^\s*\[Interface\]\s*$/im.test(text)) return 'wireguard'
  const trimmed = text.trim()
  if (trimmed.startsWith('{') || trimmed.startsWith('[')) return 'json'
  return 'openvpn'
}

export function parseEndpoints(text: string): ImportedEndpoint[] {
  if (!text.trim()) throw new Error('No configuration to import.')
  if (text.length > maxImportSize || new TextEncoder().encode(text).length > maxImportSize) {
    throw new Error('Configuration is larger than 512 KiB.')
  }
  switch (detectFormat(text)) {
    case 'json': return parseSingBoxJson(text)
    case 'wireguard': return [parseWireGuard(text)]
    default: return [parseOpenVpn(text)]
  }
}

// ---------------------------------------------------------------- sing-box

// Takes a single endpoint, a list of them, or a whole config with an
// `endpoints` array. Only types the panel has a form for are kept.
function parseSingBoxJson(text: string): ImportedEndpoint[] {
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    // Some engines include the input in SyntaxError.message. It can contain
    // credentials, so return a fixed diagnostic rather than echoing it.
    throw new Error('Invalid sing-box JSON.')
  }
  let list: unknown[]
  if (Array.isArray(parsed)) list = parsed
  else if (parsed && typeof parsed === 'object' && Array.isArray((parsed as { endpoints?: unknown[] }).endpoints)) {
    list = (parsed as { endpoints: unknown[] }).endpoints
  } else list = [parsed]

  if (list.length > maxEndpoints) throw new Error('Import at most 50 endpoints at a time.')
  const known = Object.values(EpTypes)
  const result: ImportedEndpoint[] = []
  for (const item of list) {
    if (!item || typeof item !== 'object' || Array.isArray(item)) throw new Error('Expected an endpoint object.')
    const endpoint = { ...(item as Record<string, unknown>) }
    if (typeof endpoint.type !== 'string' || !known.includes(endpoint.type)) {
      throw new Error('Unsupported endpoint type.')
    }
    if (endpoint.type === EpTypes.Warp) {
      throw new Error('Create WARP endpoints from the endpoint form instead.')
    }

    const notes: string[] = []
    // Locally scoped database IDs and panel-only metadata are never imported.
    delete endpoint.id
    if (endpoint.tls_id) notes.push('The source panel’s TLS template reference was removed.')
    delete endpoint.tls_id
    delete endpoint.ext
    if (endpoint.type === EpTypes.Wireguard) endpoint.ext = { keys: [] }
    if (endpoint.type === EpTypes.Wireguard) {
      if (typeof endpoint.address === 'string') endpoint.address = [endpoint.address]
      if (endpoint.peers === undefined) endpoint.peers = []
      if (!Array.isArray(endpoint.address) || !Array.isArray(endpoint.peers)) {
        throw new Error('WireGuard address and peers have an invalid format.')
      }
    }
    // A configuration from another machine must not instruct this server to
    // read/write local files. Require inline material or a locally selected TLS
    // template. Other types' inline options are passed to the native parser.
    assertPortable(endpoint)
    result.push({ endpoint, notes })
  }
  if (result.length == 0) throw new Error('no endpoint found')
  return result
}

function assertPortable(node: unknown, depth = 0): void {
  if (depth > 32) throw new Error('Configuration is nested too deeply.')
  if (node === null || typeof node !== 'object') return
  if (Array.isArray(node)) {
    for (const child of node) assertPortable(child, depth + 1)
    return
  }
  for (const [key, value] of Object.entries(node)) {
    if (['__proto__', 'constructor', 'prototype'].includes(key)) throw new Error('Invalid configuration key.')
    if (value && (key.endsWith('_path') || key.endsWith('_directory') || key === 'file_descriptor')) {
      throw new Error('Server-local paths or file descriptors are not imported; use inline material or choose a local TLS template.')
    }
    if (key === 'insecure' && value === true || key === 'certificate_profile' && value === 'insecure') {
      throw new Error('Insecure TLS verification is not imported.')
    }
    assertPortable(value, depth + 1)
  }
}

// ---------------------------------------------------------------- WireGuard

// wg-quick keys are case-insensitive; the value is everything after the
// first `=`, which keeps the padding of a base64 key intact.
function iniSections(text: string): { name: string, values: Record<string, string> }[] {
  const sections: { name: string, values: Record<string, string> }[] = []
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.replace(/[#;].*$/, '').trim()
    if (line.length == 0) continue
    const header = line.match(/^\[(.+)\]$/)
    if (header) {
      const name = header[1].trim().toLowerCase()
      if (!['interface', 'peer'].includes(name)) throw new Error('Unknown WireGuard section.')
      if (name === 'interface' && sections.length) throw new Error('Expected one [Interface] followed by [Peer] sections.')
      if (name === 'peer' && sections.length === 0) throw new Error('Missing WireGuard [Interface].')
      sections.push({ name, values: Object.create(null) })
      continue
    }
    const eq = line.indexOf('=')
    if (eq < 1 || sections.length === 0) throw new Error('Invalid WireGuard option.')
    const values = sections[sections.length - 1].values
    const key = line.slice(0, eq).trim().toLowerCase()
    if (!/^[a-z]+$/.test(key)) throw new Error('Invalid WireGuard option name.')
    const value = line.slice(eq + 1).trim()
    if (['address', 'allowedips'].includes(key) && values[key]) values[key] += ',' + value
    else if (values[key] && ['privatekey', 'publickey', 'presharedkey', 'endpoint', 'listenport', 'mtu', 'persistentkeepalive'].includes(key)) {
      throw new Error('Conflicting duplicate WireGuard option.')
    } else values[key] = value
  }
  return sections
}

const list = (v: string | undefined): string[] => (v ?? '').split(',').map(s => s.trim()).filter(s => s.length > 0)

function ipVersion(host: string): 4 | 6 {
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(host) && host.split('.').every(octet => Number(octet) <= 255)) return 4
  if (host.includes(':')) {
    try {
      if (new URL('http://[' + host + ']').hostname.startsWith('[')) return 6
    } catch { /* not IPv6 */ }
  }
  throw new Error('Invalid IP address.')
}

function boundedInt(value: string, min: number, max: number, label: string): number {
  if (!/^\d+$/.test(value)) throw new Error('Invalid ' + label + '.')
  const n = Number(value)
  if (!Number.isSafeInteger(n) || n < min || n > max) throw new Error('Invalid ' + label + '.')
  return n
}

// sing-box takes prefixes; wg-quick also accepts a bare address.
function asPrefix(address: string): string {
  const [ip, prefix, extra] = address.split('/')
  const max = ipVersion(ip) === 6 ? 128 : 32
  if (extra !== undefined) throw new Error('Invalid network prefix.')
  return ip + '/' + (prefix === undefined ? max : boundedInt(prefix, 0, max, 'network prefix'))
}

function networkHost(value: string): string {
  const host = value.replace(/^\[([^\]]+)\]$/, '$1')
  if (host.includes(':')) {
    ipVersion(host)
  } else if (!/^[\p{L}\p{N}_.-]+$/u.test(host) || !/[\p{L}\p{N}]/u.test(host)) {
    throw new Error('Missing or invalid endpoint host.')
  }
  return host
}

// Host:port, with an IPv6 host in brackets.
function splitHostPort(value: string): { host: string, port: number } {
  const parts = value.match(/^(\[[^\]]+\]|[^:]+):(\d+)$/)
  if (!parts) throw new Error('Expected a WireGuard endpoint in host:port form.')
  return { host: networkHost(parts[1]), port: boundedInt(parts[2], 1, 65535, 'WireGuard port') }
}

function wgKey(value: string, label: string): string {
  if (!/^[A-Za-z0-9+/]{43}=$/.test(value)) throw new Error('Missing or invalid WireGuard ' + label + '.')
  return value
}

function parseWireGuard(text: string): ImportedEndpoint {
  const sections = iniSections(text)
  const iface = sections.find(s => s.name == 'interface')?.values
  if (!iface) throw new Error('Missing WireGuard [Interface].')
  const address = list(iface.address).map(asPrefix)
  if (!address.length) throw new Error('WireGuard [Interface] needs an Address.')
  const notes: string[] = []

  const peers = sections.filter(s => s.name == 'peer').map((s, i) => {
    const v = s.values
    const allowedIPs = list(v.allowedips).map(asPrefix)
    if (!allowedIPs.length) throw new Error(`WireGuard peer ${i + 1} needs AllowedIPs.`)
    if (!v.endpoint) notes.push(`[Peer] ${i + 1} has no Endpoint`)
    const { host, port } = v.endpoint ? splitHostPort(v.endpoint) : { host: '', port: 0 }
    const peer: Record<string, unknown> = {
      address: host,
      port: port,
      public_key: wgKey(v.publickey, 'PublicKey'),
      allowed_ips: allowedIPs,
    }
    if (v.presharedkey) peer.pre_shared_key = wgKey(v.presharedkey, 'PresharedKey')
    if (v.persistentkeepalive && v.persistentkeepalive.toLowerCase() !== 'off') {
      peer.persistent_keepalive_interval = boundedInt(v.persistentkeepalive, 0, 65535, 'WireGuard keepalive')
    }
    const ignored = Object.keys(v).filter(k => !['endpoint', 'publickey', 'presharedkey', 'allowedips', 'persistentkeepalive'].includes(k))
    if (ignored.length) notes.push(`Peer ${i + 1}: ignored ` + ignored.join(', '))
    return peer
  })
  if (peers.length == 0) throw new Error('no [Peer] section')

  const endpoint: Record<string, unknown> = {
    type: EpTypes.Wireguard,
    address,
    private_key: wgKey(iface.privatekey, 'PrivateKey'),
    listen_port: iface.listenport ? boundedInt(iface.listenport, 0, 65535, 'WireGuard listen port') : 0,
    peers,
    // The public key is filled in from the private one when the import is
    // saved; there are no peer keypairs of the panel's own to keep.
    ext: { keys: [] },
  }
  if (iface.mtu) endpoint.mtu = boundedInt(iface.mtu, 1, 65535, 'WireGuard MTU')
  // DNS and the wg-quick hooks act on the client machine; an endpoint
  // resolves through sing-box's own DNS instead.
  const ignored = Object.keys(iface).filter(k => !['privatekey', 'address', 'listenport', 'mtu'].includes(k))
  if (ignored.length > 0) notes.push('ignored: ' + ignored.join(', '))
  return { endpoint, notes }
}

// ---------------------------------------------------------------- OpenVPN

// Tokenize a directive without evaluating it. Accept quotes, escaping and
// comments outside a word; do not display the source line on errors.
function words(line: string): string[] {
  const out: string[] = []
  let word = ''
  let quote = ''
  let started = false
  for (let i = 0; i < line.length; i++) {
    const c = line[i]
    if (c === '\\' && quote !== "'") {
      if (++i >= line.length) throw new Error('Incomplete OpenVPN escape.')
      word += line[i]
      started = true
    } else if (quote) {
      if (c === quote) quote = ''
      else word += c
    } else if (c === '"' || c === "'") {
      quote = c
      started = true
    } else if (!started && (c === '#' || c === ';')) {
      break
    } else if (/\s/.test(c)) {
      if (started) out.push(word)
      word = ''
      started = false
    } else {
      word += c
      started = true
    }
  }
  if (quote) throw new Error('Unclosed OpenVPN quote.')
  if (started) out.push(word)
  return out
}

// What OpenVPN accepts after `proto` or on a `remote` line, in the names
// sing-box uses. The -client/-server suffixes only matter to OpenVPN itself.
function network(proto: string | undefined): string | undefined {
  if (!proto) return undefined
  const p = proto.toLowerCase().replace(/-(client|server)$/, '')
  return ['udp', 'udp4', 'udp6', 'tcp', 'tcp4', 'tcp6'].includes(p) ? p : undefined
}

// OpenVPN process/routing settings are not executed. Report what the
// endpoint does not take over instead of silently claiming it imported all.
const nonEssential = new Set(['client', 'tls-client', 'pull', 'nobind', 'persist-key',
  'persist-tun', 'resolv-retry', 'verb', 'mute', 'auth-nocache'])
const unportableVerification = new Set(['tls-verify', 'verify-hash', 'crl-verify', 'capath', 'pkcs12',
  'pkcs11-id', 'pkcs11-providers', 'auth-token-user', 'tls-export-cert', 'cryptoapicert', 'config'])

const inlineBlocks = ['ca', 'cert', 'key', 'tls-auth', 'tls-crypt', 'tls-crypt-v2', 'secret', 'auth-user-pass']

function parseOpenVpn(text: string): ImportedEndpoint {
  const blocks: Record<string, string[]> = Object.create(null)
  const directives: string[][] = []
  const lines = text.split(/\r?\n/)
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim()
    const open = line.match(/^<([a-z0-9-]+)>$/i)
    if (open) {
      const name = open[1].toLowerCase()
      if (name === 'connection' || name === 'pkcs12' || name === 'crl-verify') {
        throw new Error('This OpenVPN inline block needs manual configuration.')
      }
      if (blocks[name]) throw new Error('Duplicate OpenVPN inline block.')
      const body: string[] = []
      for (i++; i < lines.length && lines[i].trim().toLowerCase() !== `</${name}>`; i++) {
        if (name === 'auth-user-pass') body.push(lines[i])
        else if (lines[i].trim()) body.push(lines[i].trim())
      }
      if (i === lines.length) throw new Error('Unclosed OpenVPN inline block.')
      if (!body.length) throw new Error('Empty OpenVPN inline block.')
      blocks[name] = body
      continue
    }
    if (line.length == 0 || line.startsWith('#') || line.startsWith(';')) continue
    if (line.startsWith('<')) throw new Error('Invalid OpenVPN inline block.')
    const lineWords = words(line)
    const directive = lineWords.shift()?.toLowerCase().replace(/^--/, '')
    if (!directive || !/^[a-z][a-z0-9-]*$/.test(directive)) throw new Error('Invalid OpenVPN directive.')
    if (unportableVerification.has(directive)) throw new Error('An OpenVPN verification directive needs manual configuration.')
    directives.push([directive, ...lineWords])
  }

  const notes: string[] = []
  const first = (name: string) => directives.find(d => d[0] === name)
  if (first('tls-server') || first('server') || first('server-bridge') || first('mode')?.[1] === 'server') {
    throw new Error('Import OpenVPN server endpoints as sing-box JSON.')
  }
  const requireInline = (name: string, missingMessage: string): string[] | undefined => {
    const d = first(name)
    if (d?.[1] && d[1] !== '[inline]') throw new Error(missingMessage)
    if (d && !blocks[name]) throw new Error(missingMessage)
    return blocks[name]
  }
  const ep: Record<string, unknown> = { type: EpTypes.OpenVPNClient }
  const tls: Record<string, unknown> = {}

  const dev = first('dev')?.[1] ?? ''
  if (dev.startsWith('tap') || first('dev-type')?.[1] == 'tap') {
    throw new Error('tap devices are not supported, only tun')
  }

  // Servers: the first remote is the one used. Its own port and protocol
  // win over the file-wide `port` and `proto`, as in OpenVPN.
  const remotes = directives.filter(d => d[0].toLowerCase() == 'remote')
  if (remotes.length == 0) throw new Error('no remote')
  const defaultPort = first('rport')?.[1] ?? first('port')?.[1] ?? '1194'
  const remote = remotes[0]
  if (!remote[1]) throw new Error('Missing OpenVPN remote host.')
  ep.server = networkHost(remote[1])
  ep.server_port = boundedInt(remote[2] ?? defaultPort, 1, 65535, 'OpenVPN remote port')
  const proto = remote[3] ?? first('proto')?.[1] ?? 'udp'
  ep.network = network(proto)
  if (!ep.network || proto.endsWith('-server')) throw new Error('Unsupported OpenVPN client protocol.')
  if (remotes.length > 1) notes.push('Only the first OpenVPN remote was imported.')

  // Mode: a shared secret means a static-key tunnel, with no TLS session.
  const secret = first('secret')
  const staticKey = requireInline('secret', 'Use an inline OpenVPN <secret> block; external key paths cannot be imported.')
  const keyDirection = first('key-direction')?.[1] ?? secret?.[2]
  const direction = keyDirection == '0' ? 'server' : keyDirection == '1' ? 'client' : undefined
  if (keyDirection != null && direction == null) throw new Error('Invalid OpenVPN key-direction.')
  if (staticKey) {
    if (Object.keys(blocks).some(key => !['secret', 'auth-user-pass'].includes(key)) ||
      ['ca', 'cert', 'key', 'tls-auth', 'tls-crypt', 'tls-crypt-v2', 'tls-client', 'remote-cert-tls'].some(d => first(d))) {
      throw new Error('Conflicting OpenVPN TLS and static-key settings.')
    }
    ep.mode = 'static_key'
    ep.static_key = staticKey
    if (direction) ep.key_direction = direction
    const ifconfig = first('ifconfig')
    if (!ifconfig?.[1] || !ifconfig[2] || ipVersion(ifconfig[2]) !== 4) {
      throw new Error('Static-key OpenVPN needs local and peer addresses.')
    }
    const cipher = first('cipher')?.[1]
    if (!cipher) throw new Error('Specify the static-key OpenVPN cipher.')
    ep.address = [asPrefix(ifconfig[1])]
    ep.peer_address = ifconfig[2]
    ep.cipher = cipher
  } else {
    ep.mode = 'tls'
    const cipher = first('cipher')?.[1]
    const dataCiphers = first('data-ciphers')?.[1] ?? first('ncp-ciphers')?.[1]
    if (dataCiphers) ep.data_ciphers = dataCiphers.split(':')
    // In TLS mode `cipher` is what a server too old to negotiate gets.
    const fallback = first('data-ciphers-fallback')?.[1] ?? cipher
    if (fallback) ep.data_ciphers_fallback = fallback
  }

  const auth = first('auth')?.[1]
  if (auth) ep.auth = auth
  const mtu = first('tun-mtu')?.[1]
  if (mtu) ep.mtu = boundedInt(mtu, 1, 65535, 'OpenVPN MTU')

  // Credentials: inline, or a file this panel cannot read.
  const authUserPass = first('auth-user-pass')
  if (blocks['auth-user-pass']) {
    if (blocks['auth-user-pass'].length !== 2) throw new Error('Expected two lines in <auth-user-pass>.')
    ep.username = blocks['auth-user-pass'][0]
    ep.password = blocks['auth-user-pass'][1]
  } else if (authUserPass) {
    ep.username = ''
    ep.password = ''
    notes.push('auth-user-pass asks for a username and password: fill them in on the endpoint')
  }

  const compress = first('compress')
  if (compress) ep.compression = compress[1] ?? 'stub'
  const compLzo = first('comp-lzo')
  if (compLzo) ep.compression_lzo = compLzo[1] ?? 'adaptive'
  const allowCompression = first('allow-compression')?.[1]
  if (allowCompression) ep.allow_compression = allowCompression
  if (first('route-nopull')) ep.route_no_pull = true

  if (!staticKey) {
    for (const [source, field] of [['ca', 'certificate'], ['cert', 'client_certificate'], ['key', 'client_key']]) {
      const material = requireInline(source, `Inline the OpenVPN <${source}> material; source-machine paths cannot be imported.`)
      if (material) tls[field] = material
    }
    if (!!tls.client_key !== !!tls.client_certificate) throw new Error('Import both OpenVPN client certificate and key.')

    for (const [block, type] of [['tls-auth', 'tls_auth'], ['tls-crypt', 'tls_crypt'], ['tls-crypt-v2', 'tls_crypt_v2']]) {
      const material = requireInline(block, `Inline the OpenVPN <${block}> material; source-machine paths cannot be imported.`)
      if (!material) continue
      if (tls.control_wrap) throw new Error('Conflicting OpenVPN control-wrap settings.')
      const wrap: Record<string, unknown> = { type, key: material }
      const dir = first('key-direction')?.[1] ?? first(block)?.[2]
      if (dir != null && (type !== 'tls_auth' || !['0', '1'].includes(dir))) {
        throw new Error('Invalid OpenVPN control-wrap direction.')
      }
      if (dir === '0') wrap.direction = 'server'
      if (dir === '1') wrap.direction = 'client'
      tls.control_wrap = wrap
    }

    const x509 = first('verify-x509-name')
    if (x509) {
      tls.server_name = x509[1]
      if (x509[2]) tls.server_name_type = x509[2]
    }
    // Keep sing-box's verified server-certificate defaults unless explicitly
    // narrowing verification via an EKU. Never synthesize "none".
    const remoteCert = first('remote-cert-tls')?.[1]
    const remoteEku = first('remote-cert-eku')?.[1]
    const remoteKu = first('remote-cert-ku')?.slice(1)
    const nsCertType = first('ns-cert-type')?.[1]
    if (remoteCert && (remoteCert !== 'server' || remoteEku)) throw new Error('Conflicting or insecure OpenVPN certificate-usage settings.')
    if (remoteCert) tls.remote_certificate_tls = remoteCert
    if (remoteEku) tls.remote_certificate_eku = remoteEku
    if (remoteKu?.length) tls.remote_certificate_ku = remoteKu
    if (nsCertType) tls.ns_certificate_type = nsCertType
    const fingerprint = blocks['peer-fingerprint'] ?? (first('peer-fingerprint') ? [first('peer-fingerprint')![1]] : undefined)
    // sing-box wants 64 lowercase hex digits; OpenVPN writes them in pairs.
    if (fingerprint) {
      tls.peer_fingerprint = fingerprint.map(f => {
        const digest = (f ?? '').replace(/:/g, '').toLowerCase()
        if (!/^[a-f0-9]{64}$/.test(digest)) throw new Error('Invalid OpenVPN certificate fingerprint.')
        return digest
      })
    }
    const versionMin = first('tls-version-min')?.[1]
    if (versionMin) tls.version_min = versionMin
    const versionMax = first('tls-version-max')?.[1]
    if (versionMax) tls.version_max = versionMax
    const profile = first('tls-cert-profile')?.[1]
    if (profile === 'insecure') throw new Error('Insecure OpenVPN certificate profile is not imported.')
    if (profile) tls.certificate_profile = profile

    if (!tls.certificate && !tls.peer_fingerprint) notes.push('No inline CA or fingerprint: select a trusted TLS template before creating the endpoint.')
    ep.tls = tls
  }

  const handled = new Set([...nonEssential, ...inlineBlocks, 'key-direction',
    'remote', 'rport', 'port', 'proto', 'dev', 'dev-type', 'cipher', 'data-ciphers', 'ncp-ciphers',
    'data-ciphers-fallback', 'auth', 'tun-mtu', 'compress', 'comp-lzo', 'allow-compression',
    'route-nopull', 'verify-x509-name', 'remote-cert-tls', 'remote-cert-eku',
    'remote-cert-ku', 'ns-cert-type', 'peer-fingerprint',
    'tls-version-min', 'tls-version-max', 'tls-cert-profile', 'ifconfig'])
  const ignored = [...new Set(directives.map(d => d[0].toLowerCase()).filter(d => !handled.has(d)))]
  if (ignored.length > 0) notes.push('ignored: ' + ignored.join(', '))
  const unknownBlocks = Object.keys(blocks).filter(b => !inlineBlocks.includes(b) && b != 'peer-fingerprint')
  if (unknownBlocks.length > 0) notes.push('ignored blocks: ' + unknownBlocks.join(', '))

  return { endpoint: ep, notes }
}


export function hasOpenVPNTrustAnchors(tls: unknown): boolean {
  if (!tls || typeof tls !== 'object' || Array.isArray(tls)) return false
  const fields = tls as Record<string, unknown>
  const nonEmpty = (v: unknown): boolean => typeof v === 'string' ? Boolean(v.trim()) : Array.isArray(v) && v.some(nonEmpty)
  return nonEmpty(fields.certificate) || nonEmpty(fields.certificate_path) || nonEmpty(fields.peer_fingerprint)
}

// uniqueTag turns a file name or a type into a tag no endpoint or outbound
// has yet: the core keeps both in one namespace.
export function uniqueTag(base: string, taken: Set<string>): string {
  // A tag brought by JSON is meaningful, including dots. Strip extensions
  // only on the filename path (the caller).
  const clean = base.trim().replace(/[^\p{L}\p{N}_.-]+/gu, '-').replace(/^-+|-+$/g, '').slice(0, 96) || 'endpoint'
  let tag = clean
  for (let n = 2; taken.has(tag); n++) tag = `${clean}-${n}`
  taken.add(tag)
  return tag
}
