import { useEffect, useState } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import {
  BoxIcon, ColumnsIcon, FileTextIcon, GlobeIcon, NotebookPenIcon, SquareFunctionIcon, TableIcon, WorkflowIcon, type LucideIcon,
} from 'lucide-react'
import { api, type SearchHit, type SearchHitKind } from '@/lib/api'
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Spinner } from '@/components/ui/spinner'

/** The phrases a hit must all contain, as the server splits them: quoted text is one, other text splits at spaces. */
function searchPhrases(query: string): string[] {
  const out: string[] = []
  for (const m of query.matchAll(/'([^']*)'|"([^"]*)"|(\S+)/g)) {
    const p = (m[1] ?? m[2] ?? m[3]).trim()
    if (p && !out.some((q) => q.toLowerCase() === p.toLowerCase())) out.push(p)
  }
  return out
}

const GROUPS: { heading: string; kinds: SearchHitKind[] }[] = [
  { heading: 'Tables and columns', kinds: ['table', 'column'] },
  { heading: 'Notebooks', kinds: ['notebook', 'cell'] },
  { heading: 'Analyses', kinds: ['analysis'] },
  { heading: 'Semantic models', kinds: ['cube'] },
  { heading: 'Macros', kinds: ['macro'] },
  { heading: 'Entities', kinds: ['entity'] },
]

const ICONS: Record<SearchHitKind, LucideIcon> = {
  table: TableIcon,
  column: ColumnsIcon,
  notebook: NotebookPenIcon,
  cell: FileTextIcon,
  analysis: WorkflowIcon,
  cube: BoxIcon,
  macro: SquareFunctionIcon,
  entity: GlobeIcon,
}

/**
 * Workspace search (⌘K / Ctrl K): notebooks, cells, analyses, cubes, macros, tables, columns and their notes.
 * Results come from the server, so cmdk's own filtering is off.
 */
export function SearchDialog({ wsId, open, onOpenChange }: { wsId: number; open: boolean; onOpenChange: (open: boolean) => void }) {
  const navigate = useNavigate()
  const [input, setInput] = useState('')
  const [query, setQuery] = useState('')

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        onOpenChange(!open)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onOpenChange])

  useEffect(() => {
    const t = setTimeout(() => setQuery(input.trim()), 200)
    return () => clearTimeout(t)
  }, [input])

  const phrases = searchPhrases(query)
  const searchable = phrases.some((p) => [...p].length >= 3)
  const { data: hits, isFetching, error } = useQuery({
    queryKey: ['search', wsId, query],
    queryFn: () => api.search(wsId, query),
    enabled: open && searchable,
    placeholderData: keepPreviousData,
    staleTime: 10_000,
  })

  const go = (h: SearchHit) => {
    onOpenChange(false)
    const ws = String(wsId)
    switch (h.kind) {
      case 'notebook':
        return void navigate({ to: '/w/$ws/n/$notebook', params: { ws, notebook: String(h.id) } })
      case 'cell':
        return void navigate({ to: '/w/$ws/n/$notebook', params: { ws, notebook: String(h.notebookId) }, search: { cell: h.id } })
      case 'cube':
        return void navigate({ to: '/w/$ws/cubes/$cube', params: { ws, cube: h.title } })
      case 'macro':
        return void navigate({ to: '/w/$ws/macros', params: { ws } })
      case 'entity':
        return void navigate({ to: '/w/$ws/entities', params: { ws }, search: { q: h.title } })
      default:
        return void navigate({ to: '/w/$ws/t/$table', params: { ws, table: h.table || h.title } })
    }
  }

  const shown = searchable ? (hits ?? []) : []
  // cmdk keeps the selected value across result changes; results arrive after the input changed, so the old
  // selection is gone and Enter would do nothing. Select the first hit whenever the hits change.
  const first = GROUPS.flatMap((g) => shown.filter((h) => g.kinds.includes(h.kind)))[0]
  const firstValue = first ? hitValue(first) : ''
  const [selected, setSelected] = useState('')
  const [selectedIn, setSelectedIn] = useState(hits)
  if (selectedIn !== hits) {
    setSelectedIn(hits)
    setSelected(firstValue)
  }
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="overflow-hidden p-0 sm:max-w-2xl" showCloseButton={false}>
        <DialogHeader className="sr-only">
          <DialogTitle>Search the workspace</DialogTitle>
          <DialogDescription>Notebooks, cells, analyses, semantic models, macros, tables, columns and notes.</DialogDescription>
        </DialogHeader>
        <Command shouldFilter={false} value={selected} onValueChange={setSelected} className="**:data-[slot=command-input-wrapper]:h-12 [&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-muted-foreground [&_[cmdk-group]]:px-2">
          <CommandInput
            value={input}
            onValueChange={setInput}
            placeholder="Search notebooks, SQL, tables, columns, notes… ('quoted phrase')"
          />
          <CommandList className="max-h-[min(28rem,70vh)]">
            {!searchable && (
              <div className="px-4 py-6 text-center text-sm text-muted-foreground">
                Type at least 3 characters. Every word must match; quote a phrase to find it as written.
              </div>
            )}
            {searchable && error && <div className="px-4 py-6 text-center text-sm text-destructive">{error.message}</div>}
            {searchable && !error && hits && !isFetching && <CommandEmpty>No matches.</CommandEmpty>}
            {searchable && !hits && isFetching && (
              <div className="flex items-center justify-center gap-1.5 py-6 text-sm text-muted-foreground"><Spinner /> Searching…</div>
            )}
            {GROUPS.map((g) => {
              const items = shown.filter((h) => g.kinds.includes(h.kind))
              if (!items.length) return null
              return (
                <CommandGroup key={g.heading} heading={g.heading}>
                  {items.map((h) => (
                    <SearchItem key={hitValue(h)} hit={h} phrases={phrases} onSelect={() => go(h)} />
                  ))}
                </CommandGroup>
              )
            })}
          </CommandList>
        </Command>
      </DialogContent>
    </Dialog>
  )
}

function hitValue(h: SearchHit): string {
  return `${h.kind}:${h.id}:${h.title}`
}

function SearchItem({ hit, phrases, onSelect }: { hit: SearchHit; phrases: string[]; onSelect: () => void }) {
  const Icon = ICONS[hit.kind]
  let title = hit.title
  let place = ''
  if (hit.kind === 'cell') {
    title = hit.title || `Cell ${hit.cellPosition + 1}`
    place = `${hit.notebookTitle} · ${hit.cellKind}`
  } else if (hit.kind === 'analysis') {
    place = 'analysis'
  }
  return (
    <CommandItem value={hitValue(hit)} onSelect={onSelect} className="items-start py-2">
      <Icon className="mt-0.5 text-muted-foreground" />
      <div className="min-w-0 flex-1">
        <div className="flex items-baseline gap-2">
          <span className="truncate font-medium"><Highlight text={title} phrases={phrases} /></span>
          {place && <span className="truncate text-xs text-muted-foreground">{place}</span>}
        </div>
        {hit.snippet && (
          <div className="truncate font-mono text-xs text-muted-foreground">
            <span className="mr-1.5 opacity-60">{hit.line}</span>
            <Highlight text={hit.snippet} phrases={phrases} />
          </div>
        )}
      </div>
    </CommandItem>
  )
}

/** text with every occurrence of a phrase (ignoring case) marked. */
function Highlight({ text, phrases }: { text: string; phrases: string[] }) {
  const ps = phrases.filter(Boolean).map((p) => p.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  if (!ps.length) return text
  const parts = text.split(new RegExp(`(${ps.join('|')})`, 'gi'))
  return parts.map((part, i) =>
    i % 2 === 1 ? <mark key={i} className="rounded-sm bg-yellow-200/70 px-0 text-inherit dark:bg-yellow-500/30">{part}</mark> : part,
  )
}
