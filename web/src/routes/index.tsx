import { useState } from 'react'
import { createFileRoute, redirect, useNavigate } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from '@/components/ui/empty'
import { requireSession } from '@/lib/queries'

export const Route = createFileRoute('/')({
  beforeLoad: async ({ context }) => {
    const session = await requireSession(context.queryClient)
    const first = session.workspaces[0]
    if (first) throw redirect({ to: '/w/$ws', params: { ws: String(first.id) } })
  },
  component: NoWorkspace,
})

function NoWorkspace() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [name, setName] = useState('')
  const create = useMutation({
    mutationFn: () => api.createWorkspace(name.trim()),
    onSuccess: async (w) => {
      await qc.invalidateQueries({ queryKey: ['session'] })
      void navigate({ to: '/w/$ws', params: { ws: String(w.id) } })
    },
    onError: (e) => toast.error((e as Error).message),
  })
  return (
    <div className="grid h-full place-items-center">
      <Empty className="w-80 flex-none gap-3 p-0 md:p-0">
        <EmptyHeader className="items-start gap-1 text-left">
          <EmptyTitle><h1 className="text-lg font-semibold">No workspace yet</h1></EmptyTitle>
          <EmptyDescription>Ask someone to add you to theirs, or start your own.</EmptyDescription>
        </EmptyHeader>
        <EmptyContent className="items-stretch gap-3">
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Workspace name" aria-label="Workspace name" onKeyDown={(e) => e.key === 'Enter' && name.trim() && create.mutate()} />
          <Button onClick={() => create.mutate()} disabled={!name.trim() || create.isPending}>Create workspace</Button>
        </EmptyContent>
      </Empty>
    </div>
  )
}
