import { useRef } from 'react'
import { SidebarRail, useSidebar } from '@/components/ui/sidebar'
import { clampSidebarWidth as clamp, storeSidebarWidth } from '@/lib/sidebar-width'

/**
 * The sidebar's edge: a click toggles it, as the stock rail does; dragging it while expanded sets the width.
 * While dragging, the width goes straight onto the wrapper's --sidebar-width; React hears of it once, on release.
 */
export function SidebarResizeHandle({ onResize }: { onResize: (px: number) => void }) {
  const { state, toggleSidebar } = useSidebar()
  const drag = useRef<{ x: number; width: number; wrapper: HTMLElement; moved: boolean } | null>(null)
  const dragged = useRef(false)

  return (
    <SidebarRail
      className="[[data-state=expanded]_&]:cursor-col-resize"
      title={state === 'expanded' ? 'Drag to resize, click to collapse' : 'Expand sidebar'}
      onPointerDown={(e) => {
        dragged.current = false
        const wrapper = e.currentTarget.closest<HTMLElement>('[data-slot=sidebar-wrapper]')
        const container = wrapper?.querySelector('[data-slot=sidebar-container]')
        if (state !== 'expanded' || e.button !== 0 || !wrapper || !container) return
        e.currentTarget.setPointerCapture(e.pointerId)
        drag.current = { x: e.clientX, width: container.getBoundingClientRect().width, wrapper, moved: false }
      }}
      onPointerMove={(e) => {
        const d = drag.current
        if (!d) return
        if (!d.moved && Math.abs(e.clientX - d.x) < 3) return
        d.moved = true
        d.wrapper.dataset.resizing = ''
        d.wrapper.style.setProperty('--sidebar-width', `${clamp(d.width + e.clientX - d.x)}px`)
      }}
      onPointerUp={(e) => {
        const d = drag.current
        drag.current = null
        if (!d?.moved) return
        delete d.wrapper.dataset.resizing
        dragged.current = true
        const width = clamp(d.width + e.clientX - d.x)
        storeSidebarWidth(width)
        onResize(width)
      }}
      onPointerCancel={() => {
        if (drag.current) delete drag.current.wrapper.dataset.resizing
        drag.current = null
      }}
      onClick={() => {
        if (!dragged.current) toggleSidebar()
      }}
    />
  )
}
