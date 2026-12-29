// Only the URL path describes the file. A signed query or fragment may
// itself end in an extension and must never override the selected fallback.
export function rulesetFile(url: string, fallback: string) {
  let path: string
  try { path = new URL(url).pathname }
  catch { path = url.split(/[?#]/)[0] }
  const name = path.split('/').pop() || ''
  const tag = name.replace(/\.[^.]+$/, '') || url
  const format = /\.srs$/i.test(name) ? 'binary' : /\.json$/i.test(name) ? 'source' : fallback
  return { tag, format }
}
