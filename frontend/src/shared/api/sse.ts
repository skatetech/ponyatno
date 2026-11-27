import { authorizedFetch, type RequestOptions } from './client'

export type SSEEvent = { event: string; data: unknown }

/** Parses a text/event-stream body. Comment lines (heartbeats) are skipped. */
export async function readSSE(res: Response, onEvent: (e: SSEEvent) => void): Promise<void> {
  if (!res.body) return
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  const flush = (frame: string) => {
    let event = 'message'
    const data: string[] = []
    for (const line of frame.split('\n')) {
      if (line.startsWith(':')) continue
      if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line.startsWith('data:')) data.push(line.slice(5).trimStart())
    }
    if (data.length === 0) return
    let parsed: unknown = data.join('\n')
    try {
      parsed = JSON.parse(parsed as string)
    } catch {
      // keep the raw string
    }
    onEvent({ event, data: parsed })
  }
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true }).replace(/\r\n/g, '\n')
    let idx: number
    while ((idx = buffer.indexOf('\n\n')) !== -1) {
      flush(buffer.slice(0, idx))
      buffer = buffer.slice(idx + 2)
    }
  }
  if (buffer.trim()) flush(buffer)
}

/** Opens an SSE stream with auth/refresh handling. Rejects with ApiError if the stream cannot start. */
export async function streamSSE(path: string, opts: RequestOptions, onEvent: (e: SSEEvent) => void) {
  const res = await authorizedFetch(path, opts)
  await readSSE(res, onEvent)
}
