#!/usr/bin/env bash
# Runs every k6 scenario against API_URL (default http://localhost:8080).
# Uses a local k6 if installed, otherwise the grafana/k6 Docker image.
set -euo pipefail
cd "$(dirname "$0")"
API_URL="${API_URL:-http://localhost:8080}"

if ! curl -fsS "$API_URL/healthz" >/dev/null; then
  echo "API is not reachable at $API_URL. Start it with 'make dev' (or 'make up')." >&2
  exit 1
fi

if command -v k6 >/dev/null; then
  K6=(k6 run -e "API_URL=$API_URL")
else
  # Inside the container localhost is the container itself.
  K6=(docker run --rm -i -v "$PWD:/scripts" -w /scripts -e "API_URL=${API_URL/localhost/host.docker.internal}" grafana/k6 run)
fi

status=0
SCENARIOS="${SCENARIOS:-spike login-flood chat}"
for s in $SCENARIOS; do
  "${K6[@]}" --quiet "$s.js" || status=$?
  # Give the per-IP limiter windows time to reset between scenarios.
  sleep "${PAUSE:-65}"
done
exit $status
