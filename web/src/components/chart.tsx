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
    const ro = new ResizeObserver(() => {
      chart.current?.resize()
      if (chart.current) fitCategoryLabels(chart.current)
    })
    ro.observe(ref.current)
    return () => {
      ro.disconnect()
      chart.current?.dispose()
      chart.current = null
    }
  }, [printing])

  // On printing, the redraw lands before the browser lays out the printed page; see forPrint.
  useLayoutEffect(() => {
    if (!chart.current) return
    chart.current.setOption(printing ? forPrint(option) : option, { notMerge: true })
    fitCategoryLabels(chart.current)
  }, [option, printing])

  return <div ref={ref} style={{ height }} className="echart w-full" />
}

/**
 * A category x axis that shows every label (interval 0) wraps each one to its slot's width, so long names
 * break onto more lines instead of running into their neighbours. The slot is the chart's width over the
 * category count, less the room the y axis takes and a gap.
 */
function fitCategoryLabels(chart: echarts.ECharts) {
  const opt = chart.getOption() as { xAxis?: { type?: string; data?: unknown[]; axisLabel?: { interval?: unknown } }[] }
  const x = opt.xAxis?.[0]
  if (x?.type !== 'category' || x.axisLabel?.interval !== 0 || !x.data?.length) return
  const width = Math.max(24, Math.floor((chart.getWidth() - 64) / x.data.length) - 8)
  chart.setOption({ xAxis: { axisLabel: { width, overflow: 'break' } } })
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
