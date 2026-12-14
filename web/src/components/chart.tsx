import { useLayoutEffect, useRef } from 'react'
import * as echarts from 'echarts'
import { usePrinting } from '@/lib/theme'

export function Chart({ option, height = 320 }: { option: echarts.EChartsOption; height?: number }) {
  const ref = useRef<HTMLDivElement>(null)
  const chart = useRef<echarts.ECharts | null>(null)
  const printing = usePrinting()

  // Layout effects both, init first: layout effects all run before plain ones, so a plain init would come
  // after the first setOption below and the chart would start empty. Printed, a chart is SVG: vector shapes
  // in sRGB, where a canvas would go into the PDF as a bitmap that viewers recolor and clip.
  useLayoutEffect(() => {
    if (!ref.current) return
    chart.current = echarts.init(ref.current, undefined, { renderer: printing ? 'svg' : 'canvas' })
    const ro = new ResizeObserver(() => chart.current?.resize())
    ro.observe(ref.current)
    return () => {
      ro.disconnect()
      chart.current?.dispose()
      chart.current = null
    }
  }, [printing])

  // On printing, the redraw lands before the browser lays out the printed page; see forPrint.
  useLayoutEffect(() => {
    chart.current?.setOption(printing ? forPrint(option) : option, { notMerge: true })
  }, [option, printing])

  return <div ref={ref} style={{ height }} className="echart w-full" />
}

/**
 * Paper shrinks a chart to about three quarters of its screen width, and its thin right padding with it, while
 * the left keeps the room the axis labels take: printed, the plot gets more room on the right. No animation:
 * the printed copy would catch it half-drawn.
 */
function forPrint(option: echarts.EChartsOption): echarts.EChartsOption {
  const grid = option.grid && !Array.isArray(option.grid) ? { grid: { ...option.grid, right: 40 } } : {}
  return { ...option, ...grid, animation: false }
}
