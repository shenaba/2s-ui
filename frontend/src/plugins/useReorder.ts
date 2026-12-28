// Drag-and-drop plus move-up/down for the rule lists on Rules and Dns.
//
// Takes a getter and only ever splices. Both callers pass a readonly computed
// (`rules`, `dnsRules`) that resolves to the array hanging off the config
// object, so reassigning would fail at runtime — Vue logs "Write operation
// failed: computed value is readonly" and the click silently does nothing. A
// Ref<any[]> parameter would accept those computeds at compile time and hide
// exactly that, which is why this is a getter.
export function useReorder(list: () => any[]) {
  let drag: { rows: any[], index: number } | undefined

  const onDragStart = (index: number) => { drag = { rows: list(), index } }
  const onDragEnd = () => { drag = undefined }

  const onDrop = (index: number) => {
    // A server push can replace the list between dragstart and drop.
    const from = drag
    onDragEnd()
    if (!from || from.rows !== list()) return
    const [item] = from.rows.splice(from.index, 1)
    from.rows.splice(index, 0, item)
  }

  const move = (index: number, dir: number) => {
    const arr = list()
    const to = index + dir
    if (to < 0 || to >= arr.length) return
    const item = arr[index]
    arr.splice(index, 1)
    arr.splice(to, 0, item)
  }

  return { onDragStart, onDragEnd, onDrop, move }
}
