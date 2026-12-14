import { useMemo } from 'react'
import type { ChartConfig } from '@/lib/api'
import { isNumericType } from '@/lib/query-runner'

/**
 * Fills in defaults once there are columns, as the server's Charts.resolve does: x the first column;
 * y the first numeric column besides x (KPI and histogram: may be x itself, for `SELECT count(*)`);
 * heatmap y = [a row category, a numeric value].
 */
export function useEffectiveChart(cfg: ChartConfig, columns: string[], types: string[]): ChartConfig {
  return useMemo(() => effectiveChart(cfg, columns, types), [cfg, columns, types])
}

export function effectiveChart(cfg: ChartConfig, columns: string[], types: string[]): ChartConfig {
  if (!columns.length) return cfg
  const numeric = (c: string) => isNumericType(types[columns.indexOf(c)] ?? '')
  const x = cfg.x && columns.includes(cfg.x) ? cfg.x : columns[0]
  const y = (cfg.y ?? []).filter((c) => columns.includes(c))
  const type = cfg.type ?? 'bar'
  if (type === 'heatmap') {
    if (!y[0]) {
      const row = columns.find((c) => c !== x)
      if (row) y.push(row)
    }
    if (y.length < 2) {
      const value = columns.find((c) => c !== x && c !== y[0] && numeric(c))
      if (value) y.push(value)
    }
    return { ...cfg, x, y: y.slice(0, 2) }
  }
  if (!y.length) {
    const self = type === 'kpi' || type === 'histogram'
    const firstNum = columns.find((c) => (self || c !== x) && numeric(c))
    if (firstNum) y.push(firstNum)
  }
  return { ...cfg, x, y }
}

