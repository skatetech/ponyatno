import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Search, Trash2, Upload } from 'lucide-react'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { toast } from 'sonner'
import { Can, useCan } from '@/features/auth/permissions'
import { ProgressBar } from '@/features/jobs/jobs-page'
import { api } from '@/shared/api/client'
import type { Citation, Page, RagDocument } from '@/shared/api/types'
import { isTerminal, useJob } from '@/shared/hooks/use-job'
import { formatDateTime } from '@/shared/lib/utils'
import { Badge, type BadgeVariant } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/shared/ui/card'
import { Input } from '@/shared/ui/input'
import { EmptyState, ErrorState, LoadingState, PageHeader, Pagination, Spinner } from '@/shared/ui/states'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/shared/ui/table'

const statusVariant: Record<RagDocument['status'], BadgeVariant> = {
  processing: 'warning',
  ready: 'success',
  failed: 'destructive',
}
const statusLabel: Record<RagDocument['status'], string> = {
  processing: 'индексируется',
  ready: 'готов',
  failed: 'ошибка',
}

/** Status cell: while processing, follows the ingestion job over SSE. */
function DocumentStatus({ doc }: { doc: RagDocument }) {
  const qc = useQueryClient()
  const job = useJob(doc.status === 'processing' ? doc.job_id : null)
  const finished = isTerminal(job.data)
  // When the job ends, reload the list to pick up the final status.
  useEffect(() => {
    if (finished) void qc.invalidateQueries({ queryKey: ['rag', 'documents'] })
  }, [finished, qc])
  return (
    <div className="grid gap-1">
      <Badge variant={statusVariant[doc.status]} className="w-fit">
        {statusLabel[doc.status]}
      </Badge>
      {doc.status === 'processing' && job.data && (
        <>
          <ProgressBar value={job.data.progress} />
          <span className="text-xs text-muted-foreground">{job.data.message}</span>
        </>
      )}
      {doc.status === 'failed' && <span className="max-w-xs text-xs text-destructive">{doc.error}</span>}
    </div>
  )
}

function SearchPanel() {
  const [query, setQuery] = useState('')
  const search = useMutation({
    mutationFn: (q: string) =>
      api<{ items: Citation[] }>('/rag/search', { method: 'POST', body: { query: q, top_k: 5 } }),
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (query.trim()) search.mutate(query.trim())
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle>Проверить поиск</CardTitle>
        <CardDescription>Семантический поиск по вашим документам (cosine similarity, top-5).</CardDescription>
      </CardHeader>
      <CardContent className="grid gap-3">
        <form onSubmit={submit} className="flex gap-2">
          <Input
            aria-label="Поисковый запрос"
            placeholder="О чём спросить документы?"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <Button type="submit" variant="outline" disabled={search.isPending || !query.trim()}>
            {search.isPending ? <Spinner /> : <Search />} Найти
          </Button>
        </form>
        {search.data &&
          (search.data.items.length === 0 ? (
            <p className="text-sm text-muted-foreground">Ничего не найдено.</p>
          ) : (
            <ul className="grid gap-2">
              {search.data.items.map((c) => (
                <li key={c.chunk_id} className="rounded-lg border p-3 text-sm">
                  <div className="mb-1 flex items-center justify-between text-xs text-muted-foreground">
                    <span className="font-medium text-foreground">{c.document_name}</span>
                    <span>{(c.score * 100).toFixed(0)}%</span>
                  </div>
                  {c.snippet}
                </li>
              ))}
            </ul>
          ))}
      </CardContent>
    </Card>
  )
}

export default function DocumentsPage() {
  const qc = useQueryClient()
  const canIngest = useCan('rag:ingest')
  const fileInput = useRef<HTMLInputElement>(null)
  const [page, setPage] = useState(1)

  const docs = useQuery({
    queryKey: ['rag', 'documents', page],
    queryFn: () => api<Page<RagDocument>>('/rag/documents', { query: { page, per_page: 10 } }),
    // Safety net while something is still indexing.
    refetchInterval: (q) => (q.state.data?.items.some((d) => d.status === 'processing') ? 4_000 : false),
    meta: { silent: true },
  })
  const upload = useMutation({
    mutationFn: (file: File) => {
      const form = new FormData()
      form.append('file', file)
      return api<RagDocument>('/rag/documents', { method: 'POST', body: form })
    },
    onSuccess: (doc) => {
      toast.success(`«${doc.name}» загружен, идёт индексация`)
      void qc.invalidateQueries({ queryKey: ['rag', 'documents'] })
    },
    onSettled: () => {
      if (fileInput.current) fileInput.current.value = ''
    },
  })
  const remove = useMutation({
    mutationFn: (id: string) => api(`/rag/documents/${id}`, { method: 'DELETE' }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['rag', 'documents'] }),
  })

  return (
    <>
      <PageHeader
        title="Документы"
        description="Загрузите .txt, .md или .pdf — документ разобьётся на фрагменты и попадёт в поиск для чата."
        actions={
          <Can permission="rag:ingest">
            <input
              ref={fileInput}
              type="file"
              accept=".txt,.md,.pdf"
              className="hidden"
              aria-label="Файл документа"
              onChange={(e) => e.target.files?.[0] && upload.mutate(e.target.files[0])}
            />
            <Button disabled={upload.isPending} onClick={() => fileInput.current?.click()}>
              {upload.isPending ? <Spinner /> : <Upload />} Загрузить
            </Button>
          </Can>
        }
      />
      <div className="grid gap-6">
        {docs.isPending ? (
          <LoadingState />
        ) : docs.isError ? (
          <ErrorState error={docs.error} onRetry={() => docs.refetch()} />
        ) : docs.data.items.length === 0 ? (
          <EmptyState
            title="Документов пока нет"
            description={
              canIngest
                ? 'Загрузите первый документ, затем включите «Искать в документах» в чате.'
                : 'У вас нет права загружать документы.'
            }
          />
        ) : (
          <div>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Документ</TableHead>
                  <TableHead>Статус</TableHead>
                  <TableHead>Фрагментов</TableHead>
                  <TableHead>Загружен</TableHead>
                  <TableHead className="w-12" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {docs.data.items.map((d) => (
                  <TableRow key={d.id}>
                    <TableCell className="font-medium">{d.name}</TableCell>
                    <TableCell>
                      <DocumentStatus doc={d} />
                    </TableCell>
                    <TableCell>{d.chunk_count}</TableCell>
                    <TableCell className="whitespace-nowrap text-muted-foreground">
                      {formatDateTime(d.created_at)}
                    </TableCell>
                    <TableCell>
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Удалить ${d.name}`}
                        onClick={() => confirm(`Удалить «${d.name}»?`) && remove.mutate(d.id)}
                      >
                        <Trash2 className="text-destructive" />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
            <Pagination meta={docs.data.meta} onPage={setPage} />
          </div>
        )}
        <SearchPanel />
      </div>
    </>
  )
}
