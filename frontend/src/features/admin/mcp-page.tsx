import { useMutation, useQuery } from '@tanstack/react-query'
import { Play } from 'lucide-react'
import { useState } from 'react'
import { useCan } from '@/features/auth/permissions'
import { api } from '@/shared/api/client'
import type { MCPServer, MCPTool, ToolCallResult } from '@/shared/api/types'
import { formatDateTime } from '@/shared/lib/utils'
import { Badge, type BadgeVariant } from '@/shared/ui/badge'
import { Button } from '@/shared/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/shared/ui/card'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/shared/ui/dialog'
import { Textarea } from '@/shared/ui/input'
import { Field } from '@/shared/ui/label'
import { EmptyState, ErrorState, LoadingState, PageHeader } from '@/shared/ui/states'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/shared/ui/table'

const statusVariant: Record<MCPServer['status'], BadgeVariant> = {
  connected: 'success',
  connecting: 'warning',
  error: 'destructive',
  disabled: 'secondary',
}

/** Builds a starter arguments object from the tool's JSON schema. */
function exampleArgs(schema: Record<string, unknown>): string {
  const props = (schema.properties ?? {}) as Record<string, { type?: string }>
  const out: Record<string, unknown> = {}
  for (const [key, def] of Object.entries(props)) {
    out[key] = def.type === 'number' || def.type === 'integer' ? 0 : def.type === 'boolean' ? false : ''
  }
  return JSON.stringify(out, null, 2)
}

// Rendered with key={tool.name}, so state resets when another tool is opened.
function CallDialog({ tool, onClose }: { tool: MCPTool; onClose: () => void }) {
  const [args, setArgs] = useState(() => exampleArgs(tool.input_schema))
  const [parseError, setParseError] = useState('')
  const call = useMutation({
    mutationFn: (body: { arguments: unknown }) =>
      api<ToolCallResult>(`/mcp/tools/${encodeURIComponent(tool.name)}/call`, { method: 'POST', body }),
  })
  const run = () => {
    try {
      const parsed = JSON.parse(args || '{}')
      setParseError('')
      call.mutate({ arguments: parsed })
    } catch {
      setParseError('Аргументы должны быть корректным JSON')
    }
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-mono text-base">{tool.name}</DialogTitle>
          <DialogDescription>{tool.description || 'Без описания'}</DialogDescription>
        </DialogHeader>
        <Field label="Аргументы (JSON)" htmlFor="mcp-args" error={parseError}>
          <Textarea
            id="mcp-args"
            rows={6}
            className="font-mono text-xs"
            value={args}
            onChange={(e) => setArgs(e.target.value)}
          />
        </Field>
        {call.data && (
          <div>
            <p className="mb-1 flex items-center gap-2 text-sm font-medium">
              Результат
              <Badge variant={call.data.is_error ? 'destructive' : 'success'}>
                {call.data.is_error ? 'ошибка' : 'успех'}
              </Badge>
              <span className="text-xs text-muted-foreground">{call.data.duration_ms} мс</span>
            </p>
            <pre className="max-h-56 overflow-auto whitespace-pre-wrap rounded-md bg-muted p-3 text-xs">
              {call.data.content}
            </pre>
          </div>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Закрыть
          </Button>
          <Button disabled={call.isPending} onClick={run}>
            <Play /> Вызвать
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export default function McpPage() {
  const canExecute = useCan('mcp:execute')
  const [calling, setCalling] = useState<MCPTool | null>(null)
  const servers = useQuery({
    queryKey: ['mcp', 'servers'],
    queryFn: () => api<{ items: MCPServer[] }>('/mcp/servers'),
    refetchInterval: 10_000,
    meta: { silent: true },
  })
  const tools = useQuery({
    queryKey: ['mcp', 'tools'],
    queryFn: () => api<{ items: MCPTool[] }>('/mcp/tools'),
    refetchInterval: 10_000,
    meta: { silent: true },
  })

  return (
    <>
      <PageHeader
        title="MCP tools"
        description="Серверы из mcp.json и их tools. Модель видит только разрешённые (allowedTools)."
      />
      <div className="grid gap-6">
        {servers.isPending ? (
          <LoadingState />
        ) : servers.isError ? (
          <ErrorState error={servers.error} onRetry={() => servers.refetch()} />
        ) : servers.data.items.length === 0 ? (
          <EmptyState
            title="MCP-серверы не настроены"
            description="Добавьте сервер в mcp.json и перезапустите API."
          />
        ) : (
          <div className="grid gap-4 md:grid-cols-2">
            {servers.data.items.map((s) => (
              <Card key={s.name}>
                <CardHeader>
                  <CardTitle className="flex items-center justify-between gap-2">
                    {s.name} <Badge variant={statusVariant[s.status]}>{s.status}</Badge>
                  </CardTitle>
                  <CardDescription>
                    {s.transport} · tools: {s.tool_count} · право: <code>{s.permission}</code>
                  </CardDescription>
                </CardHeader>
                <CardContent className="text-xs text-muted-foreground">
                  {s.error ? (
                    <p className="text-destructive">{s.error}</p>
                  ) : (
                    <p>Подключён: {formatDateTime(s.connected_at)}</p>
                  )}
                </CardContent>
              </Card>
            ))}
          </div>
        )}

        {tools.isPending ? null : tools.isError ? (
          <ErrorState error={tools.error} onRetry={() => tools.refetch()} />
        ) : tools.data.items.length === 0 ? (
          <EmptyState title="Tools не найдены" description="Ни один подключённый сервер не объявил tools." />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Tool</TableHead>
                <TableHead>Сервер</TableHead>
                <TableHead>Доступ</TableHead>
                <TableHead className="w-28" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {tools.data.items.map((t) => (
                <TableRow key={t.name}>
                  <TableCell>
                    <span className="font-mono text-xs font-medium">{t.name}</span>
                    <span className="block max-w-md text-xs text-muted-foreground">{t.description}</span>
                  </TableCell>
                  <TableCell>{t.server}</TableCell>
                  <TableCell>
                    <Badge variant={t.allowed ? 'success' : 'secondary'}>
                      {t.allowed ? 'разрешён' : 'не в allowedTools'}
                    </Badge>
                  </TableCell>
                  <TableCell>
                    {canExecute && t.allowed && (
                      <Button variant="outline" size="sm" onClick={() => setCalling(t)}>
                        <Play /> Вызвать
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </div>
      {calling && <CallDialog key={calling.name} tool={calling} onClose={() => setCalling(null)} />}
    </>
  )
}
