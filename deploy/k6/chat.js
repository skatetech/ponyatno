// Parallel chats on the mock provider (no external calls). Each VU streams a
// whole answer over SSE with a short think time. Run it against the stack with
// docker-compose.load.yml to measure concurrency (AI semaphore, SSE caps);
// against the default limits it mostly measures the per-user AI rate limiter.
import http from 'k6/http'
import { check, sleep } from 'k6'
import { API, authHeaders, classify, login, summary, trendStats } from './lib.js'

export const options = {
  summaryTrendStats: trendStats,
  scenarios: {
    chats: { executor: 'ramping-vus', startVUs: 0, stages: [{ target: 50, duration: '10s' }, { target: 50, duration: '20s' }, { target: 0, duration: '5s' }] },
  },
  thresholds: { resp_broken: ['count==0'], 'http_req_duration{expected_response:true}': ['p(95)<3000'] },
}

export function setup() {
  const users = [
    ['user@local.dev', 'user12345'],
    ['admin@local.dev', 'admin12345'],
  ]
  const tokens = users.map(([e, p]) => login(e, p)).filter(Boolean)
  if (tokens.length === 0) throw new Error('could not log in as the dev users; run `make seed` or use a stack with SEED_DEV_USERS=true')
  return { tokens }
}

export default function (data) {
  const token = data.tokens[__VU % data.tokens.length]
  const body = JSON.stringify({ messages: [{ role: 'user', content: 'Which fruit is the healthiest choice for breakfast?' }], use_tools: false })
  const res = http.post(`${API}/api/v1/ai/chat/stream`, body, { headers: authHeaders(token) })
  classify(res)
  sleep(0.2 + Math.random() * 0.3)
  check(res, {
    'stream completed': (r) => r.status !== 200 || r.body.includes('event: done'),
    'refusals are deliberate': (r) => [200, 429, 503].includes(r.status),
  })
}

export function handleSummary(data) {
  return summary('chat', data)
}
