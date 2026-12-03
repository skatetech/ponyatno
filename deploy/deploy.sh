#!/usr/bin/env bash
# Deploy the assistant to bims.su via `ssh myserver`.
# Builds backend binaries + runtime image locally (linux/amd64), ships them and
# the frontend to the server, runs docker compose, configures nginx, bootstraps
# an admin and checks health. Idempotent.
#
# Usage:
#   ./deploy/deploy.sh --setup     # first time: also install Docker + swap on server
#   ./deploy/deploy.sh             # subsequent deploys
#
# Integration secrets come from the local .env. JWT and PostgreSQL secrets are
# generated on the first deploy and reused from the server's ~/app/.env.production.
set -euo pipefail

HOST="${DEPLOY_HOST:-myserver}"
DOMAIN="${DEPLOY_DOMAIN:-bims.su}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BUILD="$ROOT/deploy/.build"
IMAGE="boilerplate-backend:prod"
SETUP=0
[ "${1:-}" = "--setup" ] && SETUP=1

say() { printf '\n\033[1;36m== %s\033[0m\n' "$1"; }

say "Preflight"
ssh -o BatchMode=yes -o ConnectTimeout=15 "$HOST" true
command -v docker >/dev/null || { echo "docker required locally"; exit 1; }
mkdir -p "$BUILD"

if [ "$SETUP" = 1 ]; then
  say "Server setup (Docker + swap)"
  scp -q "$ROOT/deploy/server-setup.sh" "$HOST:~/server-setup.sh"
  ssh "$HOST" 'bash ~/server-setup.sh'
fi

say "Cross-compile backend (linux/amd64)"
( cd "$ROOT/backend" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$BUILD/api" ./cmd/api )
( cd "$ROOT/backend" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$BUILD/worker" ./cmd/worker )
( cd "$ROOT/backend" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$BUILD/seed" ./cmd/seed )
( cd "$ROOT/backend" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$BUILD/mcp-demo" ./cmd/mcp-demo )

say "Build runtime image + save"
docker buildx build --platform linux/amd64 -f "$ROOT/deploy/Dockerfile.runtime" -t "$IMAGE" --load "$BUILD" >/dev/null
docker save "$IMAGE" | gzip > "$BUILD/backend.tar.gz"

say "Build frontend (same-origin API)"
( cd "$ROOT/frontend" && VITE_API_URL= npm run build >/dev/null )
tar -czf "$BUILD/dist.tar.gz" -C "$ROOT/frontend/dist" .

say "Generate production .env"
PRODUCTION_ENV="$(mktemp "$BUILD/.env.production.XXXXXX")"
trap 'rm -f "$PRODUCTION_ENV"' EXIT
{
  echo "APP_ENV=production"
  echo "HTTP_ADDR=:8080"
  echo "LOG_LEVEL=info"
  echo "REDIS_URL=redis://redis:6379/0"
  echo "AUTO_MIGRATE=false"
  echo "SEED_DEV_USERS=false"
  echo "COOKIE_SECURE=true"
  echo "COOKIE_SAMESITE=lax"
  echo "TRUSTED_PROXIES=127.0.0.1/32,172.16.0.0/12,10.0.0.0/8"
  echo "CORS_ORIGINS=https://$DOMAIN"
  echo "FILES_DIR=/data/uploads"
  echo "MCP_CONFIG=/app/mcp.json"
  echo "AGENT_CONFIG=/app/agent.json"
  echo "WORKER_EMBEDDED=false"
  echo "ASSISTANT_WEB_URL=https://$DOMAIN"
  echo "GOOGLE_REDIRECT_URL=https://$DOMAIN/api/v1/assistant/google/callback"
  echo "ASSISTANT_DEFAULT_TZ=Asia/Yakutsk"
  # Copy provider/integration keys from the local .env (values not printed).
  for k in AI_PROVIDER AI_BASE_URL AI_API_KEY AI_MODEL AI_EMBED_PROVIDER AI_MAX_TOKENS AI_DAILY_TOKEN_LIMIT \
           STT_PROVIDER STT_BASE_URL STT_API_KEY STT_MODEL \
           TELEGRAM_BOT_TOKEN TELEGRAM_BOT_USERNAME TELEGRAM_PROXY \
           GOOGLE_CLIENT_ID GOOGLE_CLIENT_SECRET GOOGLE_WORK_CALENDAR_ID GOOGLE_FAMILY_CALENDAR_ID \
           TOKEN_ENC_KEY ADMIN_TELEGRAM_IDS; do
    v="$(grep -E "^$k=" "$ROOT/.env" | head -1 | cut -d= -f2- || true)"
    if [ -n "$v" ]; then echo "$k=$v"; fi
  done
} > "$PRODUCTION_ENV"

say "Ship to $HOST"
ssh "$HOST" 'mkdir -p ~/app'
ssh "$HOST" 'set -eu
  cd "$HOME/app"
  umask 077
  env_file=.env.production
  tmp_env=$(mktemp .env.production.XXXXXX)
  trap "rm -f \"$tmp_env\"" EXIT
  if [ -e "$env_file" ] || [ -L "$env_file" ]; then
    awk "
      /^JWT_SECRET=/ { sub(/^JWT_SECRET=/, \"\"); jwt = \$0; jwt_count++ }
      /^POSTGRES_PASSWORD=/ { sub(/^POSTGRES_PASSWORD=/, \"\"); postgres = \$0; postgres_count++ }
      END {
        if (jwt_count != 1 || postgres_count != 1 || jwt == \"\" || postgres == \"\") exit 1
        print \"JWT_SECRET=\" jwt
        print \"POSTGRES_PASSWORD=\" postgres
        print \"DATABASE_URL=postgres://app:\" postgres \"@postgres:5432/app?sslmode=disable\"
      }
    " "$env_file" > "$tmp_env" || {
      echo "Production .env must be readable and contain one non-empty JWT_SECRET and POSTGRES_PASSWORD." >&2
      exit 1
    }
    cat >> "$tmp_env"
    mv -f "$tmp_env" "$env_file"
  else
    volumes=$(sudo docker volume ls --filter name=assistant-prod_pgdata --format "{{.Name}}")
    if printf "%s\n" "$volumes" | grep -Fxq assistant-prod_pgdata; then
      echo "Production .env is missing for the existing PostgreSQL volume." >&2
      exit 1
    fi
    jwt_secret=$(openssl rand -hex 32)
    postgres_password=$(openssl rand -hex 16)
    {
      printf "JWT_SECRET=%s\n" "$jwt_secret"
      printf "POSTGRES_PASSWORD=%s\n" "$postgres_password"
      printf "DATABASE_URL=postgres://app:%s@postgres:5432/app?sslmode=disable\n" "$postgres_password"
      cat
    } > "$tmp_env"
    # Publish only if another first deploy has not already installed credentials.
    ln "$tmp_env" "$env_file" || {
      echo "Could not create production .env. If it already exists, rerun to reuse its credentials." >&2
      exit 1
    }
  fi
' < "$PRODUCTION_ENV"
scp -q "$BUILD/backend.tar.gz" "$BUILD/dist.tar.gz" \
       "$ROOT/deploy/docker-compose.prod.yml" "$ROOT/deploy/nginx-bims.su.conf" \
       "$ROOT/mcp.json" "$ROOT/agent.json" "$HOST:~/app/"

say "Load image + compose up"
ssh "$HOST" 'cd ~/app && gunzip -c backend.tar.gz | sudo docker load && sudo docker compose -f docker-compose.prod.yml --env-file .env.production up -d'

say "Frontend + nginx"
ssh "$HOST" "sudo mkdir -p /var/www/$DOMAIN && sudo tar xzf ~/app/dist.tar.gz -C /var/www/$DOMAIN"
ssh "$HOST" "sudo cp /etc/nginx/sites-available/$DOMAIN /etc/nginx/sites-available/$DOMAIN.bak.\$(date +%s) 2>/dev/null || true; sudo cp ~/app/nginx-bims.su.conf /etc/nginx/sites-available/$DOMAIN && sudo nginx -t && sudo systemctl reload nginx"

say "Bootstrap admin"
ADMIN_PASSWORD="$(openssl rand -hex 12)"
ADMIN_RESULT="$(ssh "$HOST" "cd ~/app && sudo docker compose -f docker-compose.prod.yml --env-file .env.production run --rm -T migrate seed -admin-email admin@$DOMAIN -admin-password '$ADMIN_PASSWORD'")"
printf '%s\n' "$ADMIN_RESULT"
if printf '%s\n' "$ADMIN_RESULT" | grep -Fxq "admin created: admin@$DOMAIN"; then
  echo "Admin login: admin@$DOMAIN / $ADMIN_PASSWORD  (save this; shown once)"
fi

say "Health check"
sleep 5
curl -fsS "https://$DOMAIN/healthz" && echo " healthz OK"
curl -fsS "https://$DOMAIN/readyz" | python3 -c "import sys,json;d=json.load(sys.stdin);c=d['checks'];print('ai:',c.get('ai',{}).get('details',{}).get('model'));print('telegram:',c.get('telegram',{}).get('status'))"
say "Deploy done: https://$DOMAIN"
