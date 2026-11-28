// Data layer of the agent page: one query-key factory, one hook per operation.
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '@/shared/api/client'
import type {
  AgentApproval,
  AgentConfig,
  AgentConversation,
  AgentConversationDetail,
  AgentExecution,
  AgentMemory,
  Page,
} from '@/shared/api/types'

export const agentKeys = {
  all: ['agent'] as const,
  config: ['agent', 'config'] as const,
  conversations: ['agent', 'conversations'] as const,
  conversation: (id: string) => ['agent', 'conversations', id] as const,
  approvals: ['agent', 'approvals'] as const,
  memory: (q: string) => ['agent', 'memory', q] as const,
}

export function useAgentConfig() {
  return useQuery({
    queryKey: agentKeys.config,
    queryFn: ({ signal }) => api<AgentConfig>('/agent/config', { signal }),
    staleTime: 60_000,
    meta: { silent: true },
  })
}

export function useConversations() {
  return useQuery({
    queryKey: agentKeys.conversations,
    queryFn: ({ signal }) =>
      api<Page<AgentConversation>>('/agent/conversations', { query: { per_page: 50 }, signal }),
    placeholderData: keepPreviousData,
    meta: { silent: true },
  })
}

export function useConversation(id: string | null) {
  return useQuery({
    queryKey: agentKeys.conversation(id ?? ''),
    queryFn: ({ signal }) => api<AgentConversationDetail>(`/agent/conversations/${id}`, { signal }),
    enabled: !!id,
    meta: { silent: true },
  })
}

export function useDeleteConversation() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => api(`/agent/conversations/${id}`, { method: 'DELETE' }),
    onSuccess: () => qc.invalidateQueries({ queryKey: agentKeys.conversations }),
  })
}

export function usePendingApprovals() {
  return useQuery({
    queryKey: agentKeys.approvals,
    queryFn: ({ signal }) =>
      api<Page<AgentApproval>>('/agent/approvals', { query: { status: 'pending', per_page: 20 }, signal }),
    refetchInterval: 30_000,
    meta: { silent: true },
  })
}

export function useDecide() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      approval,
      approve,
      comment,
    }: {
      approval: AgentApproval
      approve: boolean
      comment?: string
    }) =>
      api<AgentApproval>(`/agent/approvals/${approval.id}/${approve ? 'approve' : 'reject'}`, {
        method: 'POST',
        body: { args_hash: approval.args_hash, comment: comment ?? '' },
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: agentKeys.all }),
  })
}

export function useCancelExecution() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => api<AgentExecution>(`/agent/executions/${id}/cancel`, { method: 'POST' }),
    onSuccess: () => qc.invalidateQueries({ queryKey: agentKeys.all }),
  })
}

export function useMemory(q: string) {
  return useQuery({
    queryKey: agentKeys.memory(q),
    queryFn: ({ signal }) => api<Page<AgentMemory>>('/agent/memory', { query: { q, per_page: 100 }, signal }),
    placeholderData: keepPreviousData,
    meta: { silent: true },
  })
}

export function useDeleteMemory() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => api(`/agent/memory/${id}`, { method: 'DELETE' }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['agent', 'memory'] }),
  })
}

export function useReviewMemory() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, approve }: { id: string; approve: boolean }) =>
      api<AgentMemory>(`/agent/memory/${id}/${approve ? 'approve' : 'reject'}`, { method: 'POST' }),
    // A 409 means another tab already reviewed the entry: refetch so the
    // stale badge and buttons disappear instead of failing forever.
    onSettled: () => qc.invalidateQueries({ queryKey: ['agent', 'memory'] }),
  })
}

export function useResetMemory() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api('/agent/memory', { method: 'DELETE' }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['agent', 'memory'] }),
  })
}
