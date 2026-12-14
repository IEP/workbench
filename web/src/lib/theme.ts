import { useSyncExternalStore } from 'react'
import { flushSync } from 'react-dom'
import { useTheme } from 'next-themes'

/** Where next-themes keeps the chosen theme: light, dark or system. */
export const THEME_STORAGE_KEY = 'wb.theme'

/** Before React renders, so a dark page doesn't flash light first. */
export function applyStoredTheme() {
  const t = localStorage.getItem(THEME_STORAGE_KEY)
  const dark = t === 'dark' || (t !== 'light' && window.matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
}

// Printing (a report saved as PDF, or ⌘P anywhere) is always on paper colors: charts redraw light and
// without animation before the browser lays the page out. flushSync makes React render, and the charts
// redraw, inside the beforeprint handler; later would be too late for the printed copy.
let printing = false
let wasDark = false
const listeners = new Set<() => void>()
const setPrinting = (value: boolean) => flushSync(() => {
  printing = value
  for (const l of listeners) l()
})
window.addEventListener('beforeprint', () => {
  wasDark = document.documentElement.classList.contains('dark')
  document.documentElement.classList.remove('dark')
  setPrinting(true)
})
window.addEventListener('afterprint', () => {
  if (wasDark) document.documentElement.classList.add('dark')
  setPrinting(false)
})
const subscribe = (l: () => void) => {
  listeners.add(l)
  return () => listeners.delete(l)
}

export const usePrinting = () => useSyncExternalStore(subscribe, () => printing)

/** Whether the page is dark now, for what draws its own colors (charts, editors) rather than using CSS. */
export function useIsDark() {
  const { resolvedTheme } = useTheme()
  return !usePrinting() && resolvedTheme === 'dark'
}
