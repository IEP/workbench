import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { SparklesIcon } from 'lucide-react'
import { toast } from 'sonner'
import { api, type Provider, type ProviderKey } from '@/lib/api'
import { llmKeysQuery } from '@/lib/queries'
import { ago } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Field, FieldLabel } from '@/components/ui/field'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter,
  AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'

const PROVIDERS: { id: Provider; name: string; model: string }[] = [
  { id: 'anthropic', name: 'Anthropic', model: 'claude-opus-5-5' },
  { id: 'openai', name: 'OpenAI', model: '' },
  { id: 'gemini', name: 'Google Gemini', model: '' },
  { id: 'openai_compatible', name: 'OpenAI-compatible', model: '' },
]

/** Bring-your-own-key: keys are stored encrypted on the server and never shown again. */
export function ProviderKeys() {
  const qc = useQueryClient()
  const { data: keys = [] } = useQuery(llmKeysQuery)
  const [provider, setProvider] = useState<Provider>('anthropic')
  const [model, setModel] = useState('claude-opus-5-5')
  const [baseUrl, setBaseUrl] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [deleting, setDeleting] = useState<ProviderKey | null>(null)
  const refresh = () => void qc.invalidateQueries({ queryKey: ['llm-keys'] })
  const add = useMutation({
    mutationFn: () => api.addLlmKey({
      provider,
      model: model.trim() || undefined,
      baseUrl: provider === 'openai_compatible' ? baseUrl.trim() : undefined,
      apiKey: apiKey.trim(),
    }),
    onSuccess: () => { setApiKey(''); refresh(); toast.success('Key saved') },
    onError: (e) => toast.error((e as Error).message),
  })
  const remove = useMutation({
    mutationFn: (id: number) => api.deleteLlmKey(id),
    onSuccess: () => { refresh(); setDeleting(null) },
    onError: (e) => toast.error((e as Error).message),
  })
  const pick = (p: Provider) => {
    setProvider(p)
    setModel(PROVIDERS.find((x) => x.id === p)!.model)
  }
  const needsModel = provider !== 'anthropic'
  return (
    <section className="grid gap-4">
      <div>
        <h2 className="text-lg font-semibold">AI assistant keys</h2>
        <p className="text-sm text-muted-foreground">
          The assistant uses your own provider account. Keys are encrypted on this server and only their last four
          characters are shown. The assistant reads your data with read-only access; it suggests cells, you add them.
        </p>
      </div>
      <div className="divide-y rounded-md border">
        {keys.map((k) => (
          <div key={k.id} className="flex items-center gap-3 px-3 py-2 text-sm">
            <div className="min-w-0 flex-1">
              <div className="truncate font-medium">{k.label}</div>
              <div className="text-xs text-muted-foreground">
                <span className="font-mono">…{k.keyLast4}</span>
                {k.baseUrl && <> · <span className="font-mono">{k.baseUrl}</span></>} · added {ago(k.createdAt)}
              </div>
            </div>
            <Badge variant="outline">{PROVIDERS.find((p) => p.id === k.provider)?.name ?? k.provider}</Badge>
            <Button variant="ghost" size="xs" onClick={() => setDeleting(k)}>Delete</Button>
          </div>
        ))}
        {!keys.length && <div className="px-3 py-3 text-sm text-muted-foreground">No keys yet.</div>}
      </div>
      <div className="grid grid-cols-[11rem_1fr] gap-2">
        <Field className="gap-1.5">
          <FieldLabel htmlFor="llm-provider">Provider</FieldLabel>
          <Select value={provider} onValueChange={(v) => pick(v as Provider)}>
            <SelectTrigger id="llm-provider" className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>{PROVIDERS.map((p) => <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>)}</SelectContent>
          </Select>
        </Field>
        <Field className="gap-1.5">
          <FieldLabel htmlFor="llm-model">Model{needsModel ? '' : ' (optional)'}</FieldLabel>
          <Input id="llm-model" value={model} onChange={(e) => setModel(e.target.value)} className="font-mono text-xs"
            placeholder={provider === 'gemini' ? 'e.g. a Gemini model id' : provider === 'openai_compatible' ? 'e.g. llama3.1' : 'model id'} />
        </Field>
        {provider === 'openai_compatible' && (
          <Field className="col-span-2 gap-1.5">
            <FieldLabel htmlFor="llm-base">Base URL (up to /v1)</FieldLabel>
            <Input id="llm-base" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} className="font-mono text-xs" placeholder="http://localhost:11434/v1" />
          </Field>
        )}
        <Field className="col-span-2 gap-1.5">
          <FieldLabel htmlFor="llm-key">API key</FieldLabel>
          <div className="flex gap-2">
            <Input id="llm-key" type="password" autoComplete="off" value={apiKey} onChange={(e) => setApiKey(e.target.value)} className="font-mono text-xs" />
            <Button onClick={() => add.mutate()} disabled={!apiKey.trim() || (needsModel && !model.trim()) || (provider === 'openai_compatible' && !baseUrl.trim()) || add.isPending}>
              <SparklesIcon /> Save key
            </Button>
          </div>
        </Field>
      </div>
      <AlertDialog open={!!deleting} onOpenChange={(o) => !o && setDeleting(null)}>
        <AlertDialogContent className="data-[size=default]:sm:max-w-sm">
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {deleting?.label}?</AlertDialogTitle>
            <AlertDialogDescription>The assistant can't use this key any more. To use it again, paste it in again.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={(e) => {
                e.preventDefault()
                if (deleting) remove.mutate(deleting.id)
              }}
            >
              Delete key
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}
