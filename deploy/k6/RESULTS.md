# Load test results

Measured on a laptop (Apple Silicon, Docker via Colima 4 CPU / 6 GB), API and
k6 on the same machine, default limits, one API replica, mock AI provider.
Numbers show behaviour under overload, not capacity of a production server.

| Scenario | Load | Result |
|---|---|---|
| `spike.js` — public endpoints | ramp 50 → 2500 req/s, 60 s, 157 498 requests | 79 198 served, 78 300 `429`, **0 broken**, 0 `503`; p95 1 ms |
| `login-flood.js` — failing logins from one IP | 300 req/s, 30 s, 9 000 requests | 13 `401`, 8 987 `429` (with `Retry-After`), **0 broken**; p95 3 ms — throttled attempts never reach Argon2 |
| `chat.js` — default limits | 50 VUs, 35 s, no think time | 45 served, the rest `429`: the per-user AI limit (30/min) dominates |
| `chat.js` — `docker-compose.load.yml` | 50 VUs streaming over SSE, think time 0.2–0.5 s | 1 560 complete answers, **0 errors**; p50 633 ms, p95 707 ms (mock provider streams ~12 words at 15 ms) |

## How to read them

- **Pass means "answers deliberately".** A response is acceptable if the server
  served it or refused it fast with `429` (rate limit) or `503` (load
  shedding). `resp_broken` counts everything else — other 5xx, timeouts,
  connection errors — and every scenario fails if it is above zero.
- **Latency of refusals matters.** Rejected requests must be as fast as served
  ones (see the `expected_response:false` threshold in `spike.js`); otherwise
  protection costs more than the work it avoids.
- **`503 overloaded` appears only when handlers are slow.** Load shedding
  triggers when more than `MAX_IN_FLIGHT` (256) requests are executing at once.
  Trivial handlers finish in about a millisecond, so the rate limiter (`429`)
  absorbs the flood first. Lower `MAX_IN_FLIGHT` or add a slow endpoint to see
  it; `middleware_test.go` covers the behaviour.
- **SSE streams are not shed.** They bypass the in-flight cap and are limited
  per user (`MAX_SSE_PER_USER`) and by the AI semaphore (`AI_MAX_CONCURRENT`).
- Volumetric network floods (L3/L4) never reach these layers: see ADR 0012,
  they are stopped at the edge (Cloudflare).

## Reproduce

```bash
make up      # stack in Docker
make load    # all scenarios, ~4 minutes (pauses let rate-limit windows reset)
# Concurrency of the AI path (limits raised):
docker compose -f docker-compose.yml -f docker-compose.load.yml --profile backend up -d api
SCENARIOS=chat make load
```
