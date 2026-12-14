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
  // in sRGB, where a canvas would go into the PDF as a bitmap that viewers recolor and clip. It is drawn at the
  // paper's width (or narrower, as on screen), not the window's, so its text prints at its size; a width given
  // to init holds through resizes.
  useLayoutEffect(() => {
    if (!ref.current) return
    const el = ref.current
    chart.current = echarts.init(el, undefined, printing
      ? { renderer: 'svg', width: Math.min(el.clientWidth || PRINT_WIDTH, PRINT_WIDTH) }
      : { renderer: 'canvas' })
    if (printing) chart.current.on('rendered', () => scalable(el))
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
 * ECharts draws its SVG at a fixed width and height with no viewBox, so where the paper's width differs from
 * the drawing's (Letter, a scale setting) the print CSS that sizes it to the page cropped the drawing (the x
 * axis, the rightmost bars) instead of scaling it. A viewBox of the drawn size makes it scale; set after
 * every render, as a resize changes it.
 */
function scalable(el: HTMLElement) {
  const svg = el.querySelector('svg')
  const w = svg?.getAttribute('width')
  const h = svg?.getAttribute('height')
  if (svg && w && h) svg.setAttribute('viewBox', `0 0 ${w} ${h}`)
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
 * A report chart's width on A4 (the narrower of A4 and Letter), in CSS px: the 182mm between the page's 14mm
 * margins (688px), less the report's print padding (8), the card's border (2) and its content's padding (24).
 * On Letter the drawing scales up by 3%, through its viewBox; see scalable.
 */
const PRINT_WIDTH = 654

/** No animation: the printed copy would catch it half-drawn. */
function forPrint(option: echarts.EChartsOption): echarts.EChartsOption {
  return { ...option, animation: false }
}
