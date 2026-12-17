import { useState } from 'react'
import { CheckIcon, ChevronDownIcon } from 'lucide-react'
import { type MemberInfo, MODIFIERS, type Modifier, baseMeasure, memberLabel, modifierDef, modifierKey, parseModifier } from '@/lib/cube'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { cn } from '@/lib/utils'

/**
 * The modifier of a panel measure in a query: none, a per-year one (YoY, index, rank…) or a per-entity
 * one (CAGR, peak year…), with its arguments. Picking one rewrites the query measure (ei.co2 →
 * ei.co2:yoy); the server checks the rest (the year dimension, no mixing of the two kinds).
 */
export function ModifierPicker({ index, measure, onChange, disabled }: {
  index: Map<string, MemberInfo>
  /** The query measure: cube.member, or cube.member:modifier(args). */
  measure: string
  onChange: (measure: string) => void
  disabled?: boolean
}) {
  const current = parseModifier(measure)
  const base = baseMeasure(measure)
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState<Modifier | null>(current)
  const def = draft ? modifierDef(draft.name) : undefined
  const cube = index.get(base)?.cube
  const others = cube ? cube.measures.filter((m) => m.name !== base) : []

  const pick = (name: string | null) => {
    if (!name) {
      onChange(base)
      setOpen(false)
      return
    }
    const d = modifierDef(name)!
    const args = d.args === 'none' ? [] : d.args === 'year' ? [''] : d.args === 'years' ? ['', ''] : d.args === 'number' ? [''] : d.args === 'numbers' ? ['', ''] : ['']
    const next = { base, name, args: current?.name === name ? current.args : args }
    if (d.args === 'none') {
      onChange(modifierKey(next))
      setOpen(false)
    } else setDraft(next)
  }
  const ready = !!draft && !!def && draft.args.every((a) => a.trim() !== '') &&
    (def.args === 'measure' || draft.args.every((a) => Number.isFinite(Number(a))))

  return (
    <Popover open={open} onOpenChange={(o) => { setOpen(o); if (o) setDraft(current) }}>
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          className={cn('flex items-center gap-0.5 rounded-sm px-1 py-0.5 text-[10px] hover:bg-accent disabled:hover:bg-transparent', current ? 'bg-run/10 text-run' : 'text-muted-foreground')}
          aria-label={`Time modifier of ${memberLabel(index, base)}`}
          title="Time modifier: YoY, index, rank, CAGR…"
        >
          {current ? current.name : 'fx'}
          {!disabled && <ChevronDownIcon className="size-2.5" />}
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-72 p-1.5 text-xs">
        <ModifierItem label="None: the measure itself" active={!draft} onClick={() => pick(null)} />
        {([false, true] as const).map((perEntity) => (
          <div key={String(perEntity)}>
            <div className="mt-1.5 px-2 py-0.5 text-[10px] font-medium tracking-wide text-muted-foreground uppercase">
              {perEntity ? 'One row per entity' : 'Per year'}
            </div>
            {MODIFIERS.filter((m) => m.perEntity === perEntity).map((m) => (
              <ModifierItem key={m.name} label={m.label} help={m.help} active={draft?.name === m.name} onClick={() => pick(m.name)} />
            ))}
          </div>
        ))}
        {draft && def && def.args !== 'none' && (
          <form
            className="mt-1.5 grid gap-1.5 border-t px-2 pt-2"
            onSubmit={(e) => {
              e.preventDefault()
              if (!ready) return
              onChange(modifierKey({ ...draft, args: draft.args.map((a) => a.trim()) }))
              setOpen(false)
            }}
          >
            <div className="flex items-center gap-1.5">
              {def.args === 'measure' ? (
                <Select value={draft.args[0] || undefined} onValueChange={(v) => setDraft({ ...draft, args: [v] })}>
                  <SelectTrigger size="sm" className="h-7 flex-1 text-xs" aria-label="Of measure"><SelectValue placeholder="Of measure…" /></SelectTrigger>
                  <SelectContent>{others.map((m) => <SelectItem key={m.name} value={m.name}>{m.title || m.name}</SelectItem>)}</SelectContent>
                </Select>
              ) : (
                draft.args.map((a, i) => (
                  <Input
                    key={i}
                    value={a}
                    inputMode="decimal"
                    placeholder={argPlaceholder(def.args, i)}
                    aria-label={argPlaceholder(def.args, i)}
                    onChange={(e) => setDraft({ ...draft, args: draft.args.map((x, j) => (j === i ? e.target.value : x)) })}
                    className="h-7 text-xs md:text-xs"
                  />
                ))
              )}
              <Button type="submit" size="xs" disabled={!ready}>Apply</Button>
            </div>
          </form>
        )}
      </PopoverContent>
    </Popover>
  )
}

const argPlaceholder = (args: string, i: number) =>
  args === 'year' ? 'Base year' : args === 'years' ? (i ? 'To year' : 'From year') : args === 'number' ? 'Threshold' : i ? 'To threshold' : 'From threshold'

function ModifierItem({ label, help, active, onClick }: { label: string; help?: string; active: boolean; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} title={help} className="flex w-full items-center gap-1.5 rounded-sm px-2 py-1 text-left hover:bg-accent">
      <CheckIcon className={cn('size-3 shrink-0', active ? 'text-run' : 'invisible')} />
      {label}
    </button>
  )
}
