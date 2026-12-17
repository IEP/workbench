import { useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, askAssistant, type AssistantEntry, type AssistantMode } from '@/lib/api'
import { assistantThreadQuery, llmKeysQuery } from '@/lib/queries'

export type Reply = Extract<AssistantEntry, { role: 'assistant' }>
export type Pending = { question: string; reply: Reply; error?: string }

// Model output can be steered by data it read: an image URL would leak whatever it embeds the moment it renders.
export const NO_IMAGES = ['img']

const KEY_STORAGE = 'wb.assistant.key'
const emptyReply = (): Reply => ({ role: 'assistant', text: '', tools: [], proposals: [], notices: [] })

/**
 * A conversation with the assistant: the caller's keys, the saved thread (of this notebook and mode), and the reply
 * streaming in. The server decides the mode it really uses (a viewer only ever gets cubes); the thread says which.
 */
export function useAssistant(wsId: number, notebookId: number, mode?: AssistantMode, opts: { enabled?: boolean } = {}) {
  const qc = useQueryClient()
  const { data: keys = [], isPending: keysLoading } = useQuery(llmKeysQuery)
  // Reading a thread creates it: only once there's a key to ask with.
  const { data: thread } = useQuery({ ...assistantThreadQuery(wsId, notebookId, mode), enabled: keys.length > 0 && (opts.enabled ?? true) })
  const [keyId, setKeyId] = useState<string>(() => localStorage.getItem(KEY_STORAGE) ?? '')
  const [pending, setPending] = useState<Pending | null>(null)
  const abort = useRef<AbortController | null>(null)
  const activeKey = keys.find((k) => String(k.id) === keyId) ?? keys[0]
  const threadKey = ['assistant', wsId, notebookId, mode ?? null]

  useEffect(() => {
    // Leaving the page stops a running reply.
    return () => abort.current?.abort()
  }, [])

  const chooseKey = (id: string) => {
    setKeyId(id)
    localStorage.setItem(KEY_STORAGE, id)
  }

  /** Sends a message; false when there's nothing to send or a reply is still running. */
  const send = async (message: string) => {
    // After a failed reply, the next message replaces it.
    if (!message || !activeKey || (pending && !pending.error)) return false
    const reply = emptyReply()
    const update = () => setPending((p) => (p ? { ...p, reply: { ...reply } } : p))
    setPending({ question: message, reply })
    const controller = new AbortController()
    abort.current = controller
    let failed = false
    try {
      await askAssistant(wsId, { keyId: activeKey.id, message, notebookId, mode }, (e) => {
        switch (e.type) {
          case 'text': reply.text += e.text; break
          case 'tool': reply.tools = [...reply.tools, { name: e.name, input: e.input }]; break
          case 'tool_result': reply.tools = reply.tools.map((t, i) => (i === reply.tools.length - 1 ? { ...t, ok: e.ok, summary: e.summary } : t)); break
          case 'cube_query': reply.tools = reply.tools.map((t, i) => (i === reply.tools.length - 1 ? { ...t, cubeQuery: e.query } : t)); break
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
      await qc.invalidateQueries({ queryKey: threadKey })
      if (!failed) setPending(null)
    }
    return true
  }

  const reset = async () => {
    abort.current?.abort()
    await api.resetAssistant(wsId, notebookId, mode)
    setPending(null)
    await qc.invalidateQueries({ queryKey: threadKey })
  }

  return {
    keys, keysLoading, activeKey, chooseKey, thread, messages: thread?.messages ?? [], pending,
    busy: !!pending && !pending.error, send, reset, stop: () => abort.current?.abort(),
  }
}
