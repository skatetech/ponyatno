import http from 'k6/http'
import { Counter } from 'k6/metrics'

export const API = (__ENV.API_URL || 'http://localhost:8080').replace(/\/$/, '')
// p(99) is not in k6's default trend stats.
export const trendStats = ['avg', 'med', 'p(90)', 'p(95)', 'p(99)', 'max']
export const JSON_HEADERS = { 'Content-Type': 'application/json' }

// "Controlled" means the server answered on purpose: it served the request, or
// it refused it fast with 429 (rate limit) / 503 (load shedding). Anything else
// (5xx other than 503, timeouts, connection errors) is a real failure.
export const served = new Counter('resp_served') // 2xx/3xx, and 401/403/404 for expected rejections
export const limited = new Counter('resp_429')
export const shed = new Counter('resp_503')
export const broken = new Counter('resp_broken')

export function classify(res, okStatuses = [200]) {
  if (okStatuses.includes(res.status)) served.add(1)
  else if (res.status === 429) limited.add(1)
  else if (res.status === 503) shed.add(1)
  else broken.add(1)
}

export function login(email, password) {
  const res = http.post(`${API}/api/v1/auth/login`, JSON.stringify({ email, password }), { headers: JSON_HEADERS })
  if (res.status !== 200) return null
  return res.json('access_token')
}

export const authHeaders = (token) => ({ ...JSON_HEADERS, Authorization: `Bearer ${token}` })

// Prints the numbers that matter, plus the full summary as JSON.
export function summary(name, data) {
  const m = data.metrics
  const get = (k, f) => (m[k] && m[k].values[f] !== undefined ? m[k].values[f] : 0)
  const total = get('http_reqs', 'count')
  const line = (label, v) => `  ${label.padEnd(26)}${v}\n`
  let out = `\n=== ${name} ===\n`
  out += line('requests', `${total} (${get('http_reqs', 'rate').toFixed(0)}/s)`)
  out += line('served', get('resp_served', 'count'))
  out += line('429 rate limited', get('resp_429', 'count'))
  out += line('503 load shed', get('resp_503', 'count'))
  out += line('broken (other 5xx/errors)', get('resp_broken', 'count'))
  out += line('latency p50 / p95 / p99', `${get('http_req_duration', 'med').toFixed(0)} / ${get('http_req_duration', 'p(95)').toFixed(0)} / ${get('http_req_duration', 'p(99)').toFixed(0)} ms (max ${get('http_req_duration', 'max').toFixed(0)})`)
  return { stdout: out, [`/tmp/k6-${name}.json`]: JSON.stringify(data, null, 2) }
}
