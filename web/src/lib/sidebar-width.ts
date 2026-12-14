const KEY = 'wb.sidebar.width'
const MIN = 192
const MAX = 448
const DEFAULT = 256

export const clampSidebarWidth = (px: number) => Math.round(Math.min(MAX, Math.max(MIN, px)))

/** The width the sidebar was dragged to last time, in px. */
export const storedSidebarWidth = () => clampSidebarWidth(Number(localStorage.getItem(KEY)) || DEFAULT)

export const storeSidebarWidth = (px: number) => localStorage.setItem(KEY, String(px))
