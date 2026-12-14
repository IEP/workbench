import type * as echarts from 'echarts'
import type { ChartConfig } from '@/lib/api'
import { isNumericType, isTemporalType } from '@/lib/query-runner'

// Categorical palette chosen to sit on the paper/ink theme (hues spread around the wheel, similar weight).
export const PALETTE = ['#2f855a', '#3b6fb6', '#c2652a', '#8b5cf6', '#b83280', '#0f766e', '#a16207', '#64748b']

export function buildOption(cfg: ChartConfig, columns: string[], types: string[], rows: unknown[][]): echarts.EChartsOption | null {
  const xi = cfg.x ? columns.indexOf(cfg.x) : -1
  const ys = (cfg.y ?? []).map((y) => columns.indexOf(y)).filter((i) => i >= 0)
  if (xi < 0 || ys.length === 0) return null

  const num = (v: unknown) => (v === null || v === undefined ? null : Number(v))
  const type = cfg.type ?? 'bar'
  const dark = document.documentElement.classList.contains('dark')
  const axisColor = dark ? '#a8a29e' : '#78716c'
  const gridColor = dark ? '#3a3633' : '#ece9e4'

  if (type === 'histogram') return histogram(rows, ys[0], columns[ys[0]], axisColor, gridColor)
  if (type === 'heatmap') return heatmap(rows, xi, ys, axisColor, dark)

  if (type === 'pie') {
    return {
      color: PALETTE,
      tooltip: { trigger: 'item' },
      legend: { type: 'scroll', bottom: 0, textStyle: { color: axisColor } },
      series: [{
        type: 'pie',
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
    grid: { left: 8, right: 16, top: 28, bottom: 8, containLabel: true },
    tooltip: { trigger: type === 'scatter' ? 'item' : 'axis' },
    legend: ys.length > 1 ? { top: 0, textStyle: { color: axisColor } } : undefined,
    xAxis: {
      type: xAxisType,
      axisLine: { lineStyle: { color: gridColor } },
      axisLabel: { color: axisColor },
      data: xAxisType === 'category' ? rows.map((r) => String(r[xi])) : undefined,
    },
    yAxis:
      type === 'combo' && ys.length > 1
        ? [
            { type: 'value', splitLine: { lineStyle: { color: gridColor } }, axisLabel: { color: axisColor } },
            { type: 'value', splitLine: { show: false }, axisLabel: { color: axisColor } },
          ]
        : { type: 'value', splitLine: { lineStyle: { color: gridColor } }, axisLabel: { color: axisColor } },
    series: ys.map((yi, i) => ({
      name: columns[yi],
      // Combo: the first value as bars, the others as lines on a second axis.
      type: type === 'combo' ? (i === 0 ? 'bar' : 'line') : type === 'area' ? 'line' : type,
      yAxisIndex: type === 'combo' && i > 0 ? 1 : 0,
      areaStyle: type === 'area' ? { opacity: 0.18 } : undefined,
      smooth: false,
      showSymbol: type === 'scatter' || rows.length < 60,
      barMaxWidth: 36,
      data: xAxisType === 'category' ? rows.map((r) => num(r[yi])) : rows.map((r) => [r[xi], num(r[yi])]),
    })) as echarts.SeriesOption[],
  }
}


/** Equal-width bins over the loaded rows (Sturges' rule, at most 50). */
function histogram(rows: unknown[][], yi: number, name: string, axisColor: string, gridColor: string): echarts.EChartsOption | null {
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
    grid: { left: 8, right: 16, top: 28, bottom: 8, containLabel: true },
    tooltip: { trigger: 'axis' },
    xAxis: {
      type: 'category',
      name,
      nameLocation: 'middle',
      nameGap: 28,
      axisLabel: { color: axisColor },
      axisLine: { lineStyle: { color: gridColor } },
      data: counts.map((_, i) => `${fmt(min + i * width)}–${fmt(min + (i + 1) * width)}`),
    },
    yAxis: { type: 'value', name: 'rows', splitLine: { lineStyle: { color: gridColor } }, axisLabel: { color: axisColor } },
    series: [{ type: 'bar', name: 'rows', barCategoryGap: '4%', data: counts }],
  }
}

/** x by y[0] categories, coloured by y[1]. */
function heatmap(rows: unknown[][], xi: number, ys: number[], axisColor: string, dark: boolean): echarts.EChartsOption | null {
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
    grid: { left: 8, right: 16, top: 8, bottom: 56, containLabel: true },
    xAxis: { type: 'category', data: xs, axisLabel: { color: axisColor }, splitArea: { show: true } },
    yAxis: { type: 'category', data: rs, axisLabel: { color: axisColor }, splitArea: { show: true } },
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
    series: [{ type: 'heatmap', data, label: { show: xs.length * rs.length <= 60 } }],
  }
}
