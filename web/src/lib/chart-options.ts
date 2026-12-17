import type * as echarts from 'echarts'
import { format, time } from 'echarts'
import type { ChartAnnotation, ChartConfig } from '@/lib/api'
import { isNumericType, isTemporalType } from '@/lib/query-runner'

// Categorical palette chosen to sit on the paper/ink theme (hues spread around the wheel, similar weight).
// Series past the palette reuse its colours with a dashed line, so no two lines look the same.
export const PALETTE = [
  '#2f855a', '#3b6fb6', '#c2652a', '#8b5cf6', '#b83280', '#0f766e',
  '#a16207', '#64748b', '#c53030', '#0891b2', '#65a30d', '#7c4a2d',
]

/** What a chart shows for a column: its label, if set. */
export function displayName(cfg: ChartConfig, column: string): string {
  return cfg.labels?.[column]?.trim() || column
}

/** The plot area shrinks to fit tick labels and axis titles (`containLabel` fits tick labels only). */
const grid = (top: number) => ({ left: 8, right: 16, top, bottom: 8, outerBoundsMode: 'same', outerBoundsContain: 'all' }) as const

/** An axis title: centred under the x axis, or above the y axis. */
const axisName = (name: string | undefined, axis: 'x' | 'y', color: string) =>
  name?.trim()
    ? axis === 'x'
      ? { name: name.trim(), nameLocation: 'middle' as const, nameGap: 28, nameTextStyle: { color } }
      : { name: name.trim(), nameTextStyle: { color, align: 'left' as const } }
    : {}

export function buildOption(cfg: ChartConfig, columns: string[], types: string[], rows: unknown[][], dark: boolean): echarts.EChartsOption | null {
  const xi = cfg.x ? columns.indexOf(cfg.x) : -1
  const ys = (cfg.y ?? []).map((y) => columns.indexOf(y)).filter((i) => i >= 0)
  if (xi < 0 || ys.length === 0) return null

  const num = (v: unknown) => (v === null || v === undefined ? null : Number(v))
  const type = cfg.type ?? 'bar'
  const axisColor = dark ? '#a8a29e' : '#78716c'
  const gridColor = dark ? '#3a3633' : '#ece9e4'

  if (type === 'histogram') return histogram(cfg, rows, ys[0], columns[ys[0]], axisColor, gridColor)
  if (type === 'heatmap') return heatmap(cfg, rows, xi, ys, columns, axisColor, dark)

  if (type === 'pie') {
    return {
      color: PALETTE,
      tooltip: { trigger: 'item' },
      legend: { type: 'scroll', bottom: 0, textStyle: { color: axisColor } },
      series: [{
        type: 'pie',
        name: displayName(cfg, columns[ys[0]]),
        radius: ['40%', '70%'],
        itemStyle: { borderColor: dark ? '#1c1917' : '#fff', borderWidth: 2 },
        data: rows.map((r) => ({ name: String(r[xi]), value: num(r[ys[0]]) ?? 0 })),
      }],
    }
  }

  const xType = types[xi] ?? ''
  const xAxisType = isTemporalType(xType) ? 'time' : isNumericType(xType) && type === 'scatter' ? 'value' : 'category'
  const categories = xAxisType === 'category' ? rows.map((r) => String(r[xi])) : []
  const series = ys.map((yi, i) => ({
    name: displayName(cfg, columns[yi]),
    // Combo: the first value as bars, the others as lines on a second axis.
    type: type === 'combo' ? (i === 0 ? 'bar' : 'line') : type === 'area' ? 'line' : type,
    yAxisIndex: type === 'combo' && i > 0 ? 1 : 0,
    areaStyle: type === 'area' ? { opacity: 0.18 } : undefined,
    smooth: false,
    // A marker on every point of a dense line hides the line; the tooltip still finds each point.
    showSymbol: type === 'scatter' || rows.length <= 20,
    lineStyle: i >= PALETTE.length ? { type: 'dashed' } : undefined,
    barMaxWidth: 36,
    data: xAxisType === 'category' ? rows.map((r) => num(r[yi])) : rows.map((r) => [r[xi], num(r[yi])]),
  })) as echarts.SeriesOption[]
  const drawn = annotate(series, cfg.annotations, xAxisType, categories, axisColor, dark)
  return {
    color: PALETTE,
    grid: grid(28),
    tooltip: drawn.length > series.length && type !== 'scatter'
      ? { trigger: 'axis', formatter: withoutGaps }
      : { trigger: type === 'scatter' ? 'item' : 'axis' },
    // One row, paged: a wrapped legend would run into the plot and the y axis title under it.
    legend: ys.length > 1 ? { type: 'scroll', top: 0, textStyle: { color: axisColor } } : undefined,
    xAxis: {
      type: xAxisType,
      ...axisName(cfg.xLabel, 'x', axisColor),
      axisLine: { lineStyle: { color: gridColor } },
      // Every category keeps its label (ECharts would drop every other one when crowded); Chart wraps them to
      // the slot width, or thins or tilts them when a single word is wider than the slot.
      axisLabel: xAxisType === 'category' ? { color: axisColor, interval: 0 } : { color: axisColor },
      data: xAxisType === 'category' ? rows.map((r) => String(r[xi])) : undefined,
    },
    yAxis:
      type === 'combo' && ys.length > 1
        ? [
            { type: 'value', ...axisName(cfg.yLabel, 'y', axisColor), splitLine: { lineStyle: { color: gridColor } }, axisLabel: { color: axisColor } },
            { type: 'value', splitLine: { show: false }, axisLabel: { color: axisColor } },
          ]
        : { type: 'value', ...axisName(cfg.yLabel, 'y', axisColor), splitLine: { lineStyle: { color: gridColor } }, axisLabel: { color: axisColor } },
    series: drawn,
  }
}

/**
 * The axis tooltip of a chart whose lines are cut at breaks: each line is several series of one name, and the
 * pieces without a value at the hovered x are left out, so a line shows once.
 */
function withoutGaps(params: unknown): string {
  type Param = { marker?: string; seriesName?: string; value?: unknown; axisValueLabel?: string }
  const list = (Array.isArray(params) ? params : [params]) as Param[]
  const value = (p: Param) => (Array.isArray(p.value) ? p.value[1] : p.value)
  const shown = list.filter((p) => value(p) !== null && value(p) !== undefined && value(p) !== '-')
  const fmt = (v: unknown) => (typeof v === 'number' ? v.toLocaleString(undefined, { maximumFractionDigits: 4 }) : String(v))
  const rows = shown.map((p) =>
    `<div>${p.marker ?? ''}${format.encodeHTML(p.seriesName ?? '')}<b style="float:right;margin-left:20px">${format.encodeHTML(fmt(value(p)))}</b></div>`)
  return `<div>${format.encodeHTML(list[0]?.axisValueLabel ?? '')}</div>${rows.join('')}`
}

/** Where an x value or annotation sits on the axis: a time, a number, or (NaN) nowhere to compare. */
function position(v: unknown, axis: 'time' | 'value' | 'category'): number {
  if (axis === 'time') return +time.parse(v)
  const s = String(v).trim()
  if (s !== '' && Number.isFinite(Number(s))) return Number(s)
  const t = +time.parse(s)
  return Number.isFinite(t) ? t : NaN
}

/**
 * Draws annotations on a chart with an x axis: events as dashed lines, series breaks as solid ones. Lines don't join
 * across a break: each line is cut into pieces of the same name and colour, so the legend still toggles it as one.
 * On a category axis an annotation sits on its category, or on the first category after it when the categories are
 * numbers or dates.
 */
export function annotate(
  series: echarts.SeriesOption[],
  annotations: ChartAnnotation[] | undefined,
  axis: 'time' | 'value' | 'category',
  categories: string[],
  axisColor: string,
  dark: boolean,
): echarts.SeriesOption[] {
  if (!series.length || axis === 'value') return series
  const marks = (annotations ?? [])
    .map((a) => {
      const x = a.x?.trim() ?? ''
      if (!x) return null
      if (axis === 'time') return Number.isFinite(position(x, axis)) ? { ...a, at: x } : null
      let i = categories.indexOf(x)
      if (i < 0) {
        const p = position(x, axis)
        i = Number.isFinite(p) ? categories.findIndex((c) => position(c, axis) >= p) : -1
      }
      return i >= 0 ? { ...a, at: categories[i], index: i } : null
    })
    .filter((a) => a !== null)
  if (!marks.length) return series

  const breakColor = dark ? '#f87171' : '#c53030'
  const markLine: echarts.MarkLineComponentOption = {
    silent: true,
    symbol: ['none', 'none'],
    animation: false,
    data: marks.map((m) => ({
      xAxis: m.at,
      lineStyle: m.kind === 'break' ? { color: breakColor, type: 'solid', width: 1.5 } : { color: axisColor, type: 'dashed', width: 1 },
      label: {
        formatter: m.kind === 'break' ? `Break${m.label ? `: ${m.label}` : ''}` : m.label,
        position: 'insideEndTop',
        color: m.kind === 'break' ? breakColor : axisColor,
        fontSize: 11,
      },
    })),
  }

  // Break positions, ascending: times on a time axis, category indexes on a category axis.
  const cuts = marks
    .filter((m) => m.kind === 'break')
    .map((m) => ('index' in m && m.index !== undefined ? m.index : position(m.at, axis)))
    .sort((a, b) => a - b)
  const out: echarts.SeriesOption[] = []
  // Every series carries the marks (drawn on top of each other), so they stay while any series is shown.
  series.forEach((s, i) => {
    if (s.type !== 'line' || !cuts.length) {
      out.push({ ...s, markLine: structuredClone(markLine) } as echarts.SeriesOption)
      return
    }
    // A line's colour comes from the palette by series index: pieces set it, so later series keep theirs.
    const color = PALETTE[i % PALETTE.length]
    const data = s.data as unknown[]
    const at = (d: unknown, j: number) => (axis === 'category' ? j : position((d as unknown[])[0], axis))
    const bounds = [-Infinity, ...cuts, Infinity]
    for (let k = 0; k < bounds.length - 1; k++) {
      const inPiece = (d: unknown, j: number) => at(d, j) >= bounds[k] && at(d, j) < bounds[k + 1]
      // Each piece gets its own style objects: ECharts writes its defaults into the ones it's given.
      out.push({
        ...s,
        markLine: k === 0 ? structuredClone(markLine) : undefined,
        itemStyle: { color },
        lineStyle: { ...s.lineStyle, color },
        areaStyle: s.areaStyle ? { ...s.areaStyle } : undefined,
        // A category axis needs every slot: values outside the piece are gaps.
        data: axis === 'category' ? data.map((d, j) => (inPiece(d, j) ? d : null)) : data.filter(inPiece),
      } as echarts.SeriesOption)
    }
  })
  return out
}


/** Equal-width bins over the loaded rows (Sturges' rule, at most 50). Axis titles default to the column and "rows". */
function histogram(cfg: ChartConfig, rows: unknown[][], yi: number, column: string, axisColor: string, gridColor: string): echarts.EChartsOption | null {
  const values = rows.map((r) => (r[yi] === null || r[yi] === undefined ? NaN : Number(r[yi]))).filter((v) => Number.isFinite(v))
  if (!values.length) return null
  let min = Infinity
  let max = -Infinity
  for (const v of values) {
    if (v < min) min = v
    if (v > max) max = v
  }
  const bins = Math.min(50, Math.max(1, Math.ceil(Math.log2(values.length)) + 1))
  const width = max > min ? (max - min) / bins : 1
  const counts = new Array<number>(bins).fill(0)
  for (const v of values) counts[Math.min(bins - 1, Math.floor((v - min) / width))]++
  const fmt = (v: number) => (Math.abs(v) >= 1000 || Number.isInteger(v) ? Math.round(v).toLocaleString() : v.toPrecision(3))
  return {
    color: PALETTE,
    grid: grid(28),
    tooltip: { trigger: 'axis' },
    xAxis: {
      type: 'category',
      ...axisName(cfg.xLabel?.trim() || displayName(cfg, column), 'x', axisColor),
      axisLabel: { color: axisColor },
      axisLine: { lineStyle: { color: gridColor } },
      data: counts.map((_, i) => `${fmt(min + i * width)}–${fmt(min + (i + 1) * width)}`),
    },
    yAxis: { type: 'value', ...axisName(cfg.yLabel?.trim() || 'rows', 'y', axisColor), splitLine: { lineStyle: { color: gridColor } }, axisLabel: { color: axisColor } },
    series: [{ type: 'bar', name: 'rows', barCategoryGap: '4%', data: counts }],
  }
}

/** x by y[0] categories, coloured by y[1]. */
function heatmap(cfg: ChartConfig, rows: unknown[][], xi: number, ys: number[], columns: string[], axisColor: string, dark: boolean): echarts.EChartsOption | null {
  if (ys.length < 2) return null
  const [ri, vi] = ys
  const xs: string[] = []
  const rs: string[] = []
  const data: [number, number, number | null][] = []
  let lo = Infinity
  let hi = -Infinity
  for (const r of rows) {
    const x = String(r[xi])
    const y = String(r[ri])
    if (!xs.includes(x)) xs.push(x)
    if (!rs.includes(y)) rs.push(y)
    const v = r[vi] === null || r[vi] === undefined ? null : Number(r[vi])
    if (v !== null && Number.isFinite(v)) {
      lo = Math.min(lo, v)
      hi = Math.max(hi, v)
    }
    data.push([xs.indexOf(x), rs.indexOf(y), v])
  }
  return {
    tooltip: { position: 'top' },
    grid: { ...grid(cfg.yLabel?.trim() ? 28 : 8), bottom: 56 },
    xAxis: { type: 'category', data: xs, ...axisName(cfg.xLabel, 'x', axisColor), axisLabel: { color: axisColor }, splitArea: { show: true } },
    yAxis: { type: 'category', data: rs, ...axisName(cfg.yLabel, 'y', axisColor), axisLabel: { color: axisColor }, splitArea: { show: true } },
    visualMap: {
      min: Number.isFinite(lo) ? lo : 0,
      max: Number.isFinite(hi) ? hi : 1,
      calculable: true,
      orient: 'horizontal',
      left: 'center',
      bottom: 0,
      textStyle: { color: axisColor },
      inRange: { color: dark ? ['#1f2a24', '#2f855a', '#9ae6b4'] : ['#f0fff4', '#68d391', '#22543d'] },
    },
    series: [{ type: 'heatmap', name: displayName(cfg, columns[vi]), data, label: { show: xs.length * rs.length <= 60 } }],
  }
}
