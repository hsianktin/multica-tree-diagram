export function visibleRow(scroller: HTMLElement) {
  const { top, bottom } = scroller.getBoundingClientRect();
  for (const row of scroller.querySelectorAll<HTMLElement>("[data-conversation-row]")) {
    const rect = row.getBoundingClientRect();
    if (rect.top >= bottom) break;
    if (rect.bottom > top) return { row, offset: rect.top - top };
  }
  return undefined;
}
