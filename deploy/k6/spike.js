// Spike on public endpoints: ramps from idle to a flood. The API must keep
// answering fast — with 200, or a deliberate 429/503 — and never fall over.
import http from 'k6/http'
import { check } from 'k6'
import { API, classify, summary, trendStats } from './lib.js'

export const options = {
  summaryTrendStats: trendStats,
  scenarios: {
    spike: {
      executor: 'ramping-arrival-rate',
      startRate: 50,
      timeUnit: '1s',
      preAllocatedVUs: 200,
      maxVUs: 1000,
      stages: [
        { target: 200, duration: '10s' },
        { target: 2500, duration: '10s' }, // the spike
        { target: 2500, duration: '20s' },
        { target: 100, duration: '10s' }, // recovery
        { target: 100, duration: '10s' },
      ],
    },
  },
  thresholds: {
    resp_broken: ['count==0'],
    // Refusals must be fast: shedding is pointless if it is slow.
    'http_req_duration{expected_response:false}': ['p(95)<500'],
  },
}

export default function () {
  const res = http.get(`${API}/healthz`)
  classify(res)
  check(res, { 'answered deliberately': (r) => [200, 429, 503].includes(r.status) })
  // Public API surface that touches the application stack (rate limiter, router, JSON).
  classify(http.get(`${API}/api/v1/me`), [401])
}

export function handleSummary(data) {
  return summary('spike', data)
}
