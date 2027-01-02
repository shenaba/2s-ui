export interface InboundTlsRow {
  tls_id?: number
  tls_enabled?: boolean
}

// Replicas have no local tls_id (their TLS lives on the node); the API's
// tls_enabled projection carries their node-side TLS state from out_json.
export function inboundTlsEnabled(item: InboundTlsRow): boolean {
  return item.tls_enabled ?? (item.tls_id ?? 0) > 0
}
