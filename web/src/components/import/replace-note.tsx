import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'

/**
 * Shown when the name given is an existing import: replacing its rows is a choice the user makes here, never
 * the default (a re-uploaded file suggests the name it was imported under). Unchecked, the import fails as
 * any taken name does.
 */
export function ReplaceNote({ table, checked, onCheckedChange }: { table: string; checked: boolean; onCheckedChange: (v: boolean) => void }) {
  return (
    <div className="flex max-w-md items-start gap-2 text-xs text-muted-foreground">
      <Checkbox id={`replace-${table}`} checked={checked} onCheckedChange={(v) => onCheckedChange(v === true)} className="mt-0.5" />
      <Label htmlFor={`replace-${table}`} className="block text-xs leading-snug font-normal text-muted-foreground">
        <span className="font-mono text-foreground">{table}</span> is already imported. Replace its rows: it keeps its name,
        so views that read it see the new rows. Analyses stored as tables on top of it aren’t rebuilt; refresh them.
      </Label>
    </div>
  )
}
