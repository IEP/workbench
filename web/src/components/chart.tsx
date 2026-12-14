import { useLayoutEffect, useRef } from 'react'
import * as echarts from 'echarts'
import { usePrinting } from '@/lib/theme'

export function Chart({ option, height = 320 }: { option: echarts.EChartsOption; height?: number }) {
  const ref = useRef<HTMLDivElement>(null)
  const chart = useRef<echarts.ECharts | null>(null)
  const printing = usePrinting()
  // The option as built: fitting labels rewrites the live axis, so a resize decides again from this.
  const built = useRef(option)

  // Layout effects both, init first: layout effects all run before plain ones, so a plain init would come
  // after the first setOption below and the chart would start empty. Printed, a chart is SVG: vector shapes
  // in sRGB, where a canvas would go into the PDF as a bitmap that viewers recolor and clip.
  useLayoutEffect(() => {
    if (!ref.current) return
    chart.current = echarts.init(ref.current, undefined, { renderer: printing ? 'svg' : 'canvas' })
    const ro = new ResizeObserver(() => {
      chart.current?.resize()
      if (chart.current) fitCategoryLabels(chart.current, built.current)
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
    built.current = option
    chart.current.setOption(printing ? forPrint(option) : option, { notMerge: true })
    fitCategoryLabels(chart.current, option)
  }, [option, printing])

  return <div ref={ref} style={{ height }} className="echart w-full" />
}

/**
 * A category x axis built to show every label (interval 0) fits them to the slot each category gets: the
 * chart's width over the category count, less the room the y axis takes and a gap.
 * - Every word fits a slot: labels wrap there, so "North America" breaks at its space, not into its neighbour.
 * - A word is wider than a slot (36 years in a narrow chart): breaking it would split "1990" into "199" and
 *   "0". A line or area chart is continuous, so ECharts thins its labels to ones that fit; bars name a group
 *   each, so their labels tilt and all stay.
 */
function fitCategoryLabels(chart: echarts.ECharts, option: echarts.EChartsOption) {
  const x = (Array.isArray(option.xAxis) ? option.xAxis[0] : option.xAxis) as
    | { type?: string; data?: unknown[]; axisLabel?: { interval?: unknown; fontSize?: number } }
    | undefined
  if (x?.type !== 'category' || x.axisLabel?.interval !== 0 || !x.data?.length) return
  const slot = Math.max(24, Math.floor((chart.getWidth() - 64) / x.data.length) - 8)
  const word = widestWord(x.data.map(String), x.axisLabel.fontSize ?? 12)
  if (word <= slot) {
    chart.setOption({ xAxis: { axisLabel: { interval: 0, rotate: 0, width: slot, overflow: 'break' } } })
    return
  }
  const series = Array.isArray(option.series) ? option.series : option.series ? [option.series] : []
  const bars = series.some((s) => s.type === 'bar')
  chart.setOption({
    xAxis: { axisLabel: bars ? { interval: 0, rotate: 45, overflow: 'none' } : { interval: 'auto', rotate: 0, overflow: 'none' } },
  })
}

let measurer: CanvasRenderingContext2D | null = null

/** The width of the widest single word across the labels, in ECharts' default label font. */
function widestWord(labels: string[], fontSize: number): number {
  measurer ??= document.createElement('canvas').getContext('2d')
  if (!measurer) return 0
  measurer.font = `${fontSize}px sans-serif`
  let widest = 0
  for (const label of labels) for (const w of label.split(/\s+/)) widest = Math.max(widest, measurer.measureText(w).width)
  return Math.ceil(widest)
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
