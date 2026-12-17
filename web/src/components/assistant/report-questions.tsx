import { useEffect, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { BarChart3Icon, MessageCircleQuestionIcon, RotateCcwIcon, SendIcon, SquareIcon, TableIcon, WrenchIcon } from 'lucide-react'
import { toast } from 'sonner'
import type { ChartConfig, ToolUse } from '@/lib/api'
import { cubesQuery } from '@/lib/queries'
import { memberIndex, memberLabel, parseCubeQuery, runCubeQuery, type MemberInfo } from '@/lib/cube'
import { useQueryResult } from '@/lib/query-runner'
import { effectiveChart } from '@/lib/use-effective-chart'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Textarea } from '@/components/ui/textarea'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { ResultGrid } from '@/components/result-grid'
import { ResultChart } from '@/components/chart-builder'
import { CubeProposal, UserBubble } from './assistant-panel'
import { NO_IMAGES, useAssistant, type Reply } from './use-assistant'

/**
 * Questions about a report's data, answered only from the workspace's cubes (the server enforces it): each answer
 * shows the cube queries it came from, with their results, so a reader can check it. Nothing is added to the
 * notebook. The thread is the asker's own, kept per report.
 */
export function ReportQuestions({ wsId, notebookId }: { wsId: number; notebookId: number }) {
  const { data: cubes, isPending: cubesLoading } = useQuery(cubesQuery(wsId))
  const usable = useMemo(() => (cubes ?? []).filter((c) => !c.problems.length), [cubes])
  const { keys, keysLoading, activeKey, chooseKey, messages, pending, busy, send, reset, stop } = useAssistant(wsId, notebookId, 'cubes', { enabled: usable.length > 0 })
  const [draft, setDraft] = useState('')
  const index = useMemo(() => memberIndex(usable), [usable])

  if (cubesLoading || keysLoading) return null
  const submit = () => {
    const message = draft.trim()
    if (message && !busy) {
      setDraft('')
      void send(message)
    }
  }

  return (
    <Card className="mt-6 gap-3 py-3 shadow-none print:hidden">
      <CardHeader className="flex flex-row items-center gap-2 px-3">
        <MessageCircleQuestionIcon className="size-4 text-muted-foreground" />
        <CardTitle className="flex-1 text-sm font-medium">Ask about this data</CardTitle>
        {usable.length > 0 && keys.length > 1 && (
          <Select value={activeKey ? String(activeKey.id) : ''} onValueChange={chooseKey}>
            <SelectTrigger size="sm" className="max-w-[190px] text-xs data-[size=sm]:h-7" aria-label="Model"><SelectValue /></SelectTrigger>
            <SelectContent>{keys.map((k) => <SelectItem key={k.id} value={String(k.id)}>{k.label}</SelectItem>)}</SelectContent>
          </Select>
        )}
        {(messages.length > 0 || pending) && (
          <Button variant="ghost" size="xs" onClick={() => void reset().catch((e: Error) => toast.error(e.message))}>
            <RotateCcwIcon /> Start over
          </Button>
        )}
      </CardHeader>
      <CardContent className="grid gap-3 px-3 text-sm">
        {!usable.length ? (
          <p className="text-muted-foreground">
            This workspace has no cubes yet, so there's nothing to answer questions from. Questions here are answered
            only from cubes: the workspace's agreed measures and the ways they can be broken down.
          </p>
        ) : !keys.length ? (
          <p className="text-muted-foreground">
            Add a key for Anthropic, OpenAI, Gemini or an OpenAI-compatible server in{' '}
            <Link to="/w/$ws/account" params={{ ws: String(wsId) }} className="underline">your settings</Link> to ask
            questions. Answers use your own key.
          </p>
        ) : (
          <>
            {!messages.length && !pending && (
              <p className="text-muted-foreground">
                Ask a question, such as “which region had the most revenue last quarter?”. Answers come only from the
                workspace's cubes, and show the query they used.
              </p>
            )}
            {messages.map((m, i) =>
              m.role === 'user' ? <UserBubble key={i} text={m.text} /> : <Answer key={i} reply={m} wsId={wsId} cubes={index} />,
            )}
            {pending && (
              <>
                <UserBubble text={pending.question} />
                <Answer reply={pending.reply} wsId={wsId} cubes={index} streaming={busy} />
                {pending.error && <Alert variant="destructive" className="border-destructive/40 bg-destructive/5 p-2"><AlertDescription>{pending.error}</AlertDescription></Alert>}
              </>
            )}
            <div className="relative">
              <Textarea
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.shiftKey) {
                    e.preventDefault()
                    submit()
                  }
                }}
                placeholder="Ask a question about these numbers…"
                rows={2}
                className="resize-none pr-11 text-sm"
                aria-label="Question"
              />
              {busy
                ? <Button size="icon-sm" variant="outline" className="absolute right-2 bottom-2" aria-label="Stop" onClick={stop}><SquareIcon /></Button>
                : <Button size="icon-sm" className="absolute right-2 bottom-2" aria-label="Ask" onClick={submit} disabled={!draft.trim()}><SendIcon /></Button>}
            </div>
          </>
        )}
      </CardContent>
    </Card>
  )
}

/** An answer: its text, then each cube query it ran with that query's result. Other steps fold away. */
function Answer({ reply, wsId, cubes, streaming }: { reply: Reply; wsId: number; cubes: Map<string, MemberInfo>; streaming?: boolean }) {
  const queries = reply.tools.filter((t): t is ToolUse & { cubeQuery: string } => !!t.cubeQuery && t.ok !== false)
  const steps = reply.tools.filter((t) => !t.cubeQuery)
  return (
    <div className="grid min-w-0 gap-2">
      {reply.text && <div className="prose-notes text-sm"><ReactMarkdown remarkPlugins={[remarkGfm]} disallowedElements={NO_IMAGES} unwrapDisallowed>{reply.text}</ReactMarkdown></div>}
      {streaming && !reply.text && <div className="text-xs text-muted-foreground">Thinking…</div>}
      {queries.map((t, i) => <AnswerQuery key={i} wsId={wsId} json={t.cubeQuery} cubes={cubes} />)}
      {steps.length > 0 && (
        <details className="text-xs text-muted-foreground">
          <summary className="cursor-pointer">{steps.length} other step{steps.length > 1 ? 's' : ''}</summary>
          <ul className="mt-1 grid gap-0.5">
            {steps.map((t, i) => (
              <li key={i} className={cn('flex gap-1.5', t.ok === false && 'text-destructive')}>
                <WrenchIcon className="mt-0.5 size-3 shrink-0" /><span className="font-mono">{t.name}</span>
                <span className="min-w-0 truncate">{t.summary}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
      {reply.notices.map((n, i) => <div key={i} className="text-xs text-muted-foreground italic">{n}</div>)}
    </div>
  )
}

/** A query an answer came from: what it asked (members, filters), and its result, run again here as a table or chart. */
function AnswerQuery({ wsId, json, cubes }: { wsId: number; json: string; cubes: Map<string, MemberInfo> }) {
  // The same query shares its result, so a reply that's saved doesn't run again.
  const key = `answer:${json}`
  const result = useQueryResult(key)
  const [view, setView] = useState<'table' | 'chart'>('table')
  // Once per query: a result that's there (or running) stays.
  const idle = result.status === 'idle'
  useEffect(() => {
    if (idle) void runCubeQuery(wsId, key, json, { limit: parseCubeQuery(json).limit || undefined })
  }, [idle, wsId, key, json])
  const labels = useMemo(() => Object.fromEntries(result.columns.map((c) => [c, memberLabel(cubes, c)])), [result.columns, cubes])
  const chart = useMemo(() => {
    const e = effectiveChart({} as ChartConfig, result.columns, result.types)
    return { ...e, labels }
  }, [result.columns, result.types, labels])
  return (
    <div className="rounded-md border">
      <div className="flex items-center gap-2 border-b px-2 py-1 text-xs">
        <span className="font-medium">Query used</span>
        <div className="ml-auto flex gap-0.5">
          <Button size="icon-xs" variant={view === 'table' ? 'secondary' : 'ghost'} aria-label="Table" onClick={() => setView('table')}><TableIcon /></Button>
          <Button size="icon-xs" variant={view === 'chart' ? 'secondary' : 'ghost'} aria-label="Chart" onClick={() => setView('chart')}><BarChart3Icon /></Button>
        </div>
      </div>
      <CubeProposal json={json} />
      <div className="border-t p-2">
        {result.status === 'error' ? (
          <div className="text-xs text-destructive">{result.error}</div>
        ) : view === 'chart' ? (
          <ResultChart effective={chart} columns={result.columns} types={result.types} rows={result.rows} empty={result.status === 'running' ? 'Running…' : 'No rows'} />
        ) : result.columns.length ? (
          <ResultGrid columns={result.columns} types={result.types} rows={result.rows} maxHeight={240} labels={labels} />
        ) : (
          <div className="text-xs text-muted-foreground">{result.status === 'running' ? 'Running…' : 'No rows'}</div>
        )}
      </div>
    </div>
  )
}
