import { useEffect, useRef, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { CheckIcon, PlusIcon, RotateCcwIcon, SendIcon, SquareIcon, WrenchIcon, XIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, askAssistant, type AssistantEntry, type ProposedCell } from '@/lib/api'
import { assistantThreadQuery, llmKeysQuery } from '@/lib/queries'
import { cellKey, runQuery } from '@/lib/query-runner'
import { describeCubeQuery, parseCubeQuery, runCubeQuery } from '@/lib/cube'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Empty, EmptyDescription, EmptyHeader } from '@/components/ui/empty'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from '@/components/ui/alert-dialog'

type Reply = Extract<AssistantEntry, { role: 'assistant' }>
const KEY_STORAGE = 'wb.assistant.key'
// Model output can be steered by data it read: an image URL would leak whatever it embeds the moment it renders.
const NO_IMAGES = ['img']
const emptyReply = (): Reply => ({ role: 'assistant', text: '', tools: [], proposals: [], notices: [] })

/** The notebook's assistant: answers stream in; proposed cells are added only when the user says so. */
export function AssistantPanel({ wsId, notebookId, canEdit, onClose, onAdded }: {
  wsId: number
  notebookId: number
  canEdit: boolean
  onClose: () => void
  onAdded: () => void
}) {
  const qc = useQueryClient()
  const { data: keys = [], isPending: keysLoading } = useQuery(llmKeysQuery)
  const { data: thread } = useQuery(assistantThreadQuery(wsId, notebookId))
  const [keyId, setKeyId] = useState<string>(() => localStorage.getItem(KEY_STORAGE) ?? '')
  const [draft, setDraft] = useState('')
  const [pending, setPending] = useState<{ question: string; reply: Reply; error?: string } | null>(null)
  const abort = useRef<AbortController | null>(null)
  const bottom = useRef<HTMLDivElement>(null)

  const activeKey = keys.find((k) => String(k.id) === keyId) ?? keys[0]
  useEffect(() => {
    bottom.current?.scrollIntoView({ block: 'end' })
  }, [thread, pending])
  useEffect(() => {
    // Leaving the page stops a running reply.
    return () => abort.current?.abort()
  }, [])

  const send = async () => {
    const message = draft.trim()
    if (!message || !activeKey || pending) return
    setDraft('')
    const reply = emptyReply()
    const update = () => setPending((p) => (p ? { ...p, reply: { ...reply } } : p))
    setPending({ question: message, reply })
    const controller = new AbortController()
    abort.current = controller
    let failed = false
    try {
      await askAssistant(wsId, { keyId: activeKey.id, message, notebookId }, (e) => {
        switch (e.type) {
          case 'text': reply.text += e.text; break
          case 'tool': reply.tools = [...reply.tools, { name: e.name, input: e.input }]; break
          case 'tool_result': reply.tools = reply.tools.map((t, i) => (i === reply.tools.length - 1 ? { ...t, ok: e.ok, summary: e.summary } : t)); break
          case 'proposal': reply.proposals = [...reply.proposals, e.cell]; break
          case 'notice': reply.notices = [...reply.notices, e.text]; break
          case 'error':
            failed = true
            setPending((p) => (p ? { ...p, error: e.message } : p))
            return
          case 'done': break
        }
        update()
      }, controller.signal)
    } catch (e) {
      if (!controller.signal.aborted) {
        failed = true
        setPending((p) => (p ? { ...p, error: (e as Error).message } : p))
      }
    } finally {
      abort.current = null
      // Swap the live reply for the saved one only once it's loaded, so nothing flickers.
      await qc.invalidateQueries({ queryKey: ['assistant', wsId, notebookId] })
      if (!failed) setPending(null)
    }
  }

  const [confirmReset, setConfirmReset] = useState(false)
  const [resetting, setResetting] = useState(false)
  const reset = async () => {
    setResetting(true)
    try {
      abort.current?.abort()
      await api.resetAssistant(wsId, notebookId)
      setPending(null)
      await qc.invalidateQueries({ queryKey: ['assistant', wsId, notebookId] })
      setConfirmReset(false)
    } catch (e) {
      toast.error((e as Error).message)
    } finally {
      setResetting(false)
    }
  }

  const messages = thread?.messages ?? []
  const busy = !!pending && !pending.error

  return (
    <aside className="fixed inset-y-0 right-0 z-30 flex w-[400px] flex-col border-l bg-background shadow-xl" aria-label="Assistant">
      <div className="flex h-12 items-center gap-2 border-b px-3">
        <span className="text-sm font-semibold">Assistant</span>
        {keys.length > 0 && (
          <Select value={activeKey ? String(activeKey.id) : ''} onValueChange={(v) => { setKeyId(v); localStorage.setItem(KEY_STORAGE, v) }}>
            <SelectTrigger size="sm" className="ml-1 max-w-[190px] text-xs data-[size=sm]:h-7" aria-label="Model"><SelectValue /></SelectTrigger>
            <SelectContent>{keys.map((k) => <SelectItem key={k.id} value={String(k.id)}>{k.label}</SelectItem>)}</SelectContent>
          </Select>
        )}
        <div className="ml-auto flex gap-0.5">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label="Start over" onClick={() => setConfirmReset(true)} disabled={!messages.length && !pending}><RotateCcwIcon /></Button>
            </TooltipTrigger>
            <TooltipContent side="bottom">Start over</TooltipContent>
          </Tooltip>
          <Button variant="ghost" size="icon-sm" aria-label="Close assistant" onClick={onClose}><XIcon /></Button>
        </div>
        <AlertDialog open={confirmReset} onOpenChange={setConfirmReset}>
          <AlertDialogContent size="sm">
            <AlertDialogHeader>
              <AlertDialogTitle>Start over?</AlertDialogTitle>
              <AlertDialogDescription>This conversation is deleted for good; your notebook isn't changed.</AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              {/* Stays open until the conversation is gone, so a failure shows while it's still up. */}
              <AlertDialogAction variant="destructive" disabled={resetting} onClick={(e) => { e.preventDefault(); void reset() }}>
                {resetting && <Spinner />} Start over
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </div>

      <div className="min-w-0 flex-1 space-y-4 overflow-x-hidden overflow-y-auto px-3 py-4 text-sm">
        {!keysLoading && !keys.length && (
          <Empty className="flex-none rounded-md border p-4 md:p-4">
            <EmptyHeader>
              <EmptyDescription>
                Add a key for Anthropic, OpenAI, Gemini or an OpenAI-compatible server in{' '}
                <Link to="/w/$ws/account" params={{ ws: String(wsId) }}>your settings</Link> to use the assistant.
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
        {keys.length > 0 && !messages.length && !pending && (
          <p className="text-muted-foreground">
            Ask about your data: “which regions grew fastest?”, “find duplicates in orders”. The assistant looks at your
            tables with read-only access and can suggest cells for this notebook.
          </p>
        )}
        {messages.map((m, i) =>
          m.role === 'user'
            ? <UserBubble key={i} text={m.text} />
            : <ReplyView key={i} reply={m} canEdit={canEdit} wsId={wsId} notebookId={notebookId} onAdded={onAdded} />,
        )}
        {pending && (
          <>
            <UserBubble text={pending.question} />
            <ReplyView reply={pending.reply} canEdit={canEdit} wsId={wsId} notebookId={notebookId} onAdded={onAdded} streaming={busy} />
            {pending.error && <Alert variant="destructive" className="border-destructive/40 bg-destructive/5 p-2"><AlertDescription>{pending.error}</AlertDescription></Alert>}
          </>
        )}
        <div ref={bottom} />
      </div>

      <div className="border-t p-3">
        <div className="relative">
          <Textarea
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault()
                void send()
              }
            }}
            placeholder={activeKey ? 'Ask about your data…' : 'Add a provider key first'}
            disabled={!activeKey}
            rows={3}
            className="resize-none pr-11 text-sm"
            aria-label="Message to the assistant"
          />
          {busy
            ? <Button size="icon-sm" variant="outline" className="absolute right-2 bottom-2" aria-label="Stop" onClick={() => abort.current?.abort()}><SquareIcon /></Button>
            : <Button size="icon-sm" className="absolute right-2 bottom-2" aria-label="Send" onClick={() => void send()} disabled={!draft.trim() || !activeKey}><SendIcon /></Button>}
        </div>
        <div className="mt-1.5 text-[11px] text-muted-foreground">Enter to send · Shift+Enter for a new line · uses your own provider key</div>
      </div>
    </aside>
  )
}

function UserBubble({ text }: { text: string }) {
  return <div className="ml-8 rounded-lg bg-accent px-3 py-2 whitespace-pre-wrap">{text}</div>
}

function ReplyView({ reply, canEdit, wsId, notebookId, onAdded, streaming }: {
  reply: Reply
  canEdit: boolean
  wsId: number
  notebookId: number
  onAdded: () => void
  streaming?: boolean
}) {
  return (
    <div className="grid min-w-0 gap-2">
      {reply.tools.map((t, i) => (
        <details key={i} className="group min-w-0 overflow-hidden rounded-md border bg-muted/40 px-2 py-1 text-xs">
          <summary className={cn('flex cursor-pointer list-none items-center gap-1.5', t.ok === false && 'text-destructive')}>
            <WrenchIcon className="size-3 shrink-0" />
            <span className="font-mono">{t.name}</span>
            <span className="min-w-0 flex-1 truncate text-muted-foreground">{t.summary ?? '…'}</span>
          </summary>
          <pre className="mt-1 max-h-48 overflow-auto font-mono text-[11px] whitespace-pre-wrap">{JSON.stringify(t.input, null, 2)}</pre>
        </details>
      ))}
      {reply.text && <div className="prose-notes text-sm"><ReactMarkdown remarkPlugins={[remarkGfm]} disallowedElements={NO_IMAGES} unwrapDisallowed>{reply.text}</ReactMarkdown></div>}
      {streaming && !reply.text && <div className="text-xs text-muted-foreground">Thinking…</div>}
      {reply.proposals.map((p, i) => <Proposal key={i} cell={p} canEdit={canEdit} wsId={wsId} notebookId={notebookId} onAdded={onAdded} />)}
      {reply.notices.map((n, i) => <div key={i} className="text-xs text-muted-foreground italic">{n}</div>)}
    </div>
  )
}

function Proposal({ cell, canEdit, wsId, notebookId, onAdded }: {
  cell: ProposedCell
  canEdit: boolean
  wsId: number
  notebookId: number
  onAdded: () => void
}) {
  const [added, setAdded] = useState(false)
  const add = async () => {
    try {
      if (cell.kind === 'chart') {
        const sql = await api.addCell(wsId, notebookId, 'sql', undefined, cell.content)
        await api.addCell(wsId, notebookId, 'chart', undefined, '', { sourceCellId: sql.id, ...cell.chart })
        // Charts draw from the source cell's result in this browser: run it so the chart shows at once.
        void runQuery(wsId, cellKey(sql.id), sql.content, { cellId: sql.id })
      } else if (cell.kind === 'cube') {
        const cube = await api.addCell(wsId, notebookId, 'cube', undefined, cell.content)
        // Like a chart's query: run it, so its result is there to read (and plot) at once.
        void runCubeQuery(wsId, cellKey(cube.id), cube.content, { cellId: cube.id })
      } else {
        await api.addCell(wsId, notebookId, cell.kind, undefined, cell.content)
      }
      setAdded(true)
      onAdded()
    } catch (e) {
      toast.error((e as Error).message)
    }
  }
  return (
    <div className="rounded-md border">
      <div className="flex items-center gap-2 border-b px-2 py-1.5 text-xs">
        <span className="font-medium">{cell.title ?? (cell.kind === 'sql' ? 'Suggested query' : cell.kind === 'chart' ? 'Suggested chart' : cell.kind === 'cube' ? 'Suggested cube query' : 'Suggested note')}</span>
        <span className="text-muted-foreground">
          {cell.kind === 'chart' ? `${cell.chart.type} · x ${cell.chart.x} · y ${cell.chart.y.join(', ')}` : cell.kind}
        </span>
        {canEdit && (
          <Button size="xs" variant={added ? 'ghost' : 'outline'} className="ml-auto" onClick={() => void add()} disabled={added}>
            {added ? <><CheckIcon /> Added</> : <><PlusIcon /> Add to notebook</>}
          </Button>
        )}
      </div>
      {cell.kind === 'cube' ? <CubeProposal json={cell.content} /> : (
        <pre className="max-h-56 overflow-auto px-2 py-1.5 font-mono text-[11px] whitespace-pre-wrap">{cell.content}</pre>
      )}
    </div>
  )
}

/** A proposed cube query: what it shows and by what, then its filters; the JSON on request. */
function CubeProposal({ json }: { json: string }) {
  const q = parseCubeQuery(json)
  const rows: [string, string[]][] = [
    ['Measures', q.measures],
    ['By', [...q.dimensions, ...q.timeDimensions.filter((t) => t.granularity).map((t) => `${t.dimension} (${t.granularity})`)]],
    ['Filters', q.filters.map((f) => `${f.member} ${f.operator} ${f.values.join(', ')}`.trim())],
    ['Segments', q.segments],
    ['Dates', q.timeDimensions.filter((t) => t.dateRange?.length).map((t) => `${t.dimension}: ${t.dateRange!.join(' – ')}`)],
  ]
  return (
    <div className="grid gap-1 px-2 py-1.5 text-xs">
      <div className="text-muted-foreground">{describeCubeQuery(q)}</div>
      {rows.filter(([, v]) => v.length).map(([k, v]) => (
        <div key={k} className="flex gap-2">
          <span className="w-16 shrink-0 text-muted-foreground">{k}</span>
          <span className="min-w-0 font-mono text-[11px] break-words">{v.join(', ')}</span>
        </div>
      ))}
      <details>
        <summary className="cursor-pointer text-[11px] text-muted-foreground">JSON</summary>
        <pre className="max-h-40 overflow-auto font-mono text-[11px] whitespace-pre-wrap">{json}</pre>
      </details>
    </div>
  )
}
