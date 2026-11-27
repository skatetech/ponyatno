#!/usr/bin/env bash
# End-to-end smoke test against a running stack (default http://localhost:8080).
# Covers the readiness criteria: register → login → /me → refresh → logout,
# permissions (403), items CRUD, audit trail, health, AI on the mock provider
# (plain, streaming, tool call), a background job, and a RAG document.
# Needs only curl and python3.
set -uo pipefail

API_URL="${API_URL:-http://localhost:8080}"
A="$API_URL/api/v1"
JAR="$(mktemp)"
trap 'rm -f "$JAR"' EXIT
fails=0

pass() { printf '  \033[32m✓\033[0m %s\n' "$1"; }
fail() { printf '  \033[31m✗ %s\033[0m\n' "$1"; fails=$((fails + 1)); }
step() { printf '\n%s\n' "$1"; }
json() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)" 2>/dev/null; }
check() { # check "description" expected actual
  if [ "$2" = "$3" ]; then pass "$1"; else fail "$1 (expected '$2', got '$3')"; fi
}
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

EMAIL="smoke-$(date +%s)-$RANDOM@example.com"
PASSWORD="smoke-password-1"

step "Health"
check "GET /healthz" 200 "$(code "$API_URL/healthz")"
ready="$(curl -s "$API_URL/readyz")"
status="$(echo "$ready" | json "d['status']")"
if [ "$status" = "ok" ] || [ "$status" = "degraded" ]; then pass "GET /readyz → $status"; else fail "GET /readyz → '$status'"; fi
check "postgres is up" ok "$(echo "$ready" | json "d['checks']['postgres']['status']")"

step "Auth"
reg="$(curl -s -c "$JAR" -X POST "$A/auth/register" -H 'Content-Type: application/json' \
  -d "{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\",\"name\":\"Smoke\"}")"
TOKEN="$(echo "$reg" | json "d['access_token']")"
[ -n "$TOKEN" ] && pass "register" || { fail "register: $reg"; exit 1; }
check "refresh token is an HttpOnly cookie" 1 "$(grep -c 'HttpOnly' "$JAR")"
check "refresh token is not in the response body" 0 "$(echo "$reg" | grep -c refresh)"
H=(-H "Authorization: Bearer $TOKEN")

login="$(curl -s -c "$JAR" -X POST "$A/auth/login" -H 'Content-Type: application/json' -d "{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\"}")"
TOKEN="$(echo "$login" | json "d['access_token']")"
H=(-H "Authorization: Bearer $TOKEN")
[ -n "$TOKEN" ] && pass "login" || fail "login: $login"
# Built in a variable: bash 3.2 (macOS) mis-parses nested quotes inside $(...).
BAD_LOGIN="{\"email\":\"$EMAIL\",\"password\":\"nope-nope-1\"}"
check "wrong password → 401" 401 "$(code -X POST "$A/auth/login" -H 'Content-Type: application/json' -d "$BAD_LOGIN")"
check "GET /me" "$EMAIL" "$(curl -s "$A/me" "${H[@]}" | json "d['email']")"
check "no token → 401" 401 "$(code "$A/me")"

OLD_COOKIE="$(awk '/refresh_token/ {print $7}' "$JAR" | tail -1)"
refreshed="$(curl -s -b "$JAR" -c "$JAR" -X POST "$A/auth/refresh")"
NEW="$(echo "$refreshed" | json "d['access_token']")"
[ -n "$NEW" ] && pass "refresh" || fail "refresh: $refreshed"
TOKEN="$NEW"; H=(-H "Authorization: Bearer $TOKEN")
NEW_COOKIE="$(awk '/refresh_token/ {print $7}' "$JAR" | tail -1)"
[ "$OLD_COOKIE" != "$NEW_COOKIE" ] && pass "refresh token rotated" || fail "refresh token was not rotated"

step "Permissions and items"
check "user lacks users:read → 403" 403 "$(code "$A/users" "${H[@]}")"
check "user lacks audit:read → 403" 403 "$(code "$A/audit" "${H[@]}")"
item="$(curl -s -X POST "$A/items" "${H[@]}" -H 'Content-Type: application/json' -d '{"title":"Smoke item"}')"
ITEM_ID="$(echo "$item" | json "d['id']")"
[ -n "$ITEM_ID" ] && pass "create item" || fail "create item: $item"
check "validation error → 422" 422 "$(code -X POST "$A/items" "${H[@]}" -H 'Content-Type: application/json' -d '{"title":""}')"
check "update item" done "$(curl -s -X PATCH "$A/items/$ITEM_ID" "${H[@]}" -H 'Content-Type: application/json' -d '{"status":"done"}' | json "d['status']")"
check "list items" 1 "$(curl -s "$A/items" "${H[@]}" | json "d['meta']['total']")"

step "Audit trail"
sleep 1 # audit is written asynchronously through the queue
actions="$(curl -s "$A/me/audit" "${H[@]}" | json "' '.join(e['action'] for e in d['items'])")"
for a in auth.register auth.login auth.refresh items.create items.update; do
  case " $actions " in *" $a "*) pass "audited: $a" ;; *) fail "missing audit event: $a (have: $actions)" ;; esac
done

step "AI (mock provider)"
chat="$(curl -s -X POST "$A/ai/chat" "${H[@]}" -H 'Content-Type: application/json' -d '{"messages":[{"role":"user","content":"hello"}]}')"
check "POST /ai/chat" "Mock answer to: hello" "$(echo "$chat" | json "d['message']['content']")"
stream="$(curl -sN -X POST "$A/ai/chat/stream" "${H[@]}" -H 'Content-Type: application/json' -d '{"messages":[{"role":"user","content":"stream me"}]}')"
case "$stream" in *"event: delta"*"event: usage"*"event: done"*) pass "SSE stream: delta → usage → done" ;; *) fail "SSE stream malformed: $stream" ;; esac
tool="$(curl -sN -X POST "$A/ai/chat/stream" "${H[@]}" -H 'Content-Type: application/json' -d '{"messages":[{"role":"user","content":"What time is it?"}]}')"
case "$tool" in *"event: tool_call"*"event: tool_result"*) pass "tool call visible in the stream" ;; *) fail "no tool call in the stream: $tool" ;; esac
mcp="$(curl -sN -X POST "$A/ai/chat/stream" "${H[@]}" -H 'Content-Type: application/json' -d '{"messages":[{"role":"user","content":"/tool demo__add {\"a\":40,\"b\":2}"}]}')"
case "$mcp" in *'"name":"demo__add"'*'"content":"42"'*) pass "MCP tool demo__add called through chat" ;; *) fail "MCP tool call failed: $mcp" ;; esac

step "Background job"
job="$(curl -s -X POST "$A/jobs/demo" "${H[@]}" -H 'Content-Type: application/json' -d '{"steps":3,"step_ms":100}')"
JOB_ID="$(echo "$job" | json "d['id']")"
[ -n "$JOB_ID" ] && pass "job enqueued" || fail "enqueue job: $job"
state=""
for _ in $(seq 1 30); do
  state="$(curl -s "$A/jobs/$JOB_ID" "${H[@]}" | json "d['status']")"
  [ "$state" = "succeeded" ] || [ "$state" = "failed" ] && break
  sleep 0.5
done
check "job finished" succeeded "$state"

step "RAG"
DOC="$(mktemp -t smoke-doc).md"
printf 'The smoke test handbook says the office cat is called Biscuit.\n' > "$DOC"
doc="$(curl -s -X POST "$A/rag/documents" "${H[@]}" -F "file=@$DOC")"
rm -f "$DOC"
DOC_ID="$(echo "$doc" | json "d['id']")"
if [ -z "$DOC_ID" ]; then
  fail "upload document: $doc"
else
  state=""
  for _ in $(seq 1 30); do
    state="$(curl -s "$A/rag/documents/$DOC_ID" "${H[@]}" | json "d['status']")"
    [ "$state" = "ready" ] || [ "$state" = "failed" ] && break
    sleep 0.5
  done
  check "document indexed" ready "$state"
  rag="$(curl -sN -X POST "$A/ai/chat/stream" "${H[@]}" -H 'Content-Type: application/json' \
    -d '{"messages":[{"role":"user","content":"What is the office cat called?"}],"use_rag":true,"use_tools":false}')"
  case "$rag" in *"event: citations"*"Biscuit"*) pass "answer comes with citations" ;; *) fail "no citations: $rag" ;; esac
fi

step "Logout"
check "logout" 204 "$(code -b "$JAR" -c "$JAR" -X POST "$A/auth/logout")"
check "refresh after logout → 401" 401 "$(code -b "$JAR" -X POST "$A/auth/refresh")"

echo
if [ "$fails" -eq 0 ]; then
  printf '\033[32mSmoke test passed.\033[0m\n'
else
  printf '\033[31mSmoke test failed: %d check(s).\033[0m\n' "$fails"
  exit 1
fi
