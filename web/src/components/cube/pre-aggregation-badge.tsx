import { LayersIcon } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import type { CompiledCubeQuery } from '@/lib/api'
import { ago } from '@/lib/utils'

/** Says the result came from a rollup table, and how old that table is (it may lag the tables it summarizes). */
export function PreAggregationBadge({ compiled }: { compiled: CompiledCubeQuery | null }) {
  if (!compiled?.preAggregation) return null
  return (
    <Badge variant="run" className="font-normal" title="Read from the pre-aggregation's table: its data is as of its last refresh">
      <LayersIcon />
      Served from pre-aggregation <span className="font-mono">{compiled.preAggregation}</span>
      {compiled.refreshedAt && ` · refreshed ${ago(compiled.refreshedAt)}`}
    </Badge>
  )
}
