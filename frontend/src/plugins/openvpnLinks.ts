import { computed, type Ref } from 'vue'
import Data from '@/store/modules/data'
import type { Client } from '@/types/clients'

// Pritunl discards query parameters. Keep both import paths in sync across
// the client drawer and QR dialog, including names with reserved characters.
export function useOpenvpnLinks(client: Ref<Pick<Client, 'name' | 'inbounds'>>) {
  const ovpnDownloads = computed(() => {
    const { subURI, inbounds } = Data()
    const { name, inbounds: ids } = client.value
    if (!subURI || !name || !ids?.length) return []
    const assigned = new Set(ids)
    return inbounds
      .filter(i => i.type === 'openvpn' && i.enable !== false && assigned.has(i.id))
      .map(i => {
        const node = String(i.tag).replace(/^ovpn-/, '')
        return { node, url: subURI + 'ovpn/' + encodeURIComponent(name) + '/' + encodeURIComponent(node) }
      })
  })
  const pritunlSub = computed(() => ovpnDownloads.value.length
    ? Data().subURI + 'pritunl/' + encodeURIComponent(client.value.name)
    : '')
  return { pritunlSub, ovpnDownloads }
}
