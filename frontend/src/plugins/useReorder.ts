// A drop describes a new order, never mutates a websocket snapshot.
// Send the previous order as well so a concurrent sort cannot be undone.
export function useReorder<T extends { id: number }>(list: () => T[]) {
  let drag: { rows: T[], index: number } | undefined

  const onDragStart = (index: number) => { drag = { rows: list(), index } }
  const onDragEnd = () => { drag = undefined }
  function move(index: number, to: number) {
    const rows = list()
    if (!rows[index] || !rows[to] || index === to) return
    const from = rows.map(r => r.id)
    const ids = [...from]
    ids.splice(to, 0, ...ids.splice(index, 1))
    return { ids, from }
  }
  function onDrop(index: number) {
    const from = drag
    onDragEnd()
    if (from && from.rows === list()) return move(from.index, index)
  }
  return { onDragStart, onDragEnd, onDrop, move }
}
