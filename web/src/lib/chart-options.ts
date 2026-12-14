import type * as echarts from 'echarts'
import type { ChartConfig } from '@/lib/api'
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
  return {
    color: PALETTE,
    grid: grid(28),
    tooltip: { trigger: type === 'scatter' ? 'item' : 'axis' },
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
    series: ys.map((yi, i) => ({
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
    })) as echarts.SeriesOption[],
  }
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
