// Credential stuffing: a flood of failing logins from one address. Expect 401
// for the first few, then 429 with Retry-After — and no CPU meltdown from
// hashing: throttled requests are rejected before Argon2 runs.
import http from 'k6/http'
import { check } from 'k6'
import { API, JSON_HEADERS, classify, summary, trendStats } from './lib.js'

export const options = {
  summaryTrendStats: trendStats,
  scenarios: {
    flood: { executor: 'constant-arrival-rate', rate: 300, timeUnit: '1s', duration: '30s', preAllocatedVUs: 100, maxVUs: 500 },
  },
  thresholds: {
    resp_broken: ['count==0'],
    http_req_duration: ['p(95)<1000'],
    resp_429: ['count>0'],
  },
}

export default function () {
  const email = `victim${__VU % 5}@example.com`
  const res = http.post(`${API}/api/v1/auth/login`, JSON.stringify({ email, password: 'wrong-password' }), { headers: JSON_HEADERS })
  classify(res, [401])
  check(res, {
    '401 or 429': (r) => r.status === 401 || r.status === 429,
    '429 carries Retry-After': (r) => r.status !== 429 || Number(r.headers['Retry-After']) > 0,
  })
}

export function handleSummary(data) {
  return summary('login-flood', data)
}
