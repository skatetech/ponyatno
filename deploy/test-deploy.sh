#!/usr/bin/env bash
# Exercise the deploy entry point against an isolated, simulated SSH host.
set -euo pipefail

fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
mkdir -p "$fixture"/{bin,deploy,backend,frontend,server}
cp "$(dirname "$0")/deploy.sh" "$fixture/deploy/"
export SERVER_HOME="$fixture/server"
export DEPLOY_HOST=test-server DEPLOY_DOMAIN=example.test
export PATH="$fixture/bin:$PATH"

cat > "$fixture/bin/stub" <<'SH'
#!/usr/bin/env bash
set -eu
case "${0##*/}" in
  ssh)
    if [ "$1" = -o ]; then exit 0; fi
    case "$2" in
      'mkdir -p ~/app'|'set -eu'*)
        HOME="$SERVER_HOME" sh -c "$2"
        ;;
      *' up -d')
        touch "$SERVER_HOME/compose-started"
        ;;
      *'-admin-email'*)
        if [ -e "$SERVER_HOME/admin-created" ]; then
          echo "user already exists, nothing changed: admin@example.test"
        else
          touch "$SERVER_HOME/admin-created"
          echo "admin created: admin@example.test"
        fi
        ;;
    esac
    ;;
  sudo) exec "$@" ;;
  docker)
    if [ "$1" = volume ] && [ -e "$SERVER_HOME/has-pgdata" ]; then
      echo assistant-prod_pgdata
    fi
    ;;
  scp) touch "$SERVER_HOME/files-shipped" ;;
  curl) printf '{"checks":{}}\n' ;;
esac
SH
chmod +x "$fixture/bin/stub"
for cmd in ssh sudo docker go npm tar scp curl sleep; do
  ln -s stub "$fixture/bin/$cmd"
done

run_deploy() {
  bash "$fixture/deploy/deploy.sh" > "$fixture/output" 2>&1
}

env_file="$SERVER_HOME/app/.env.production"
printf 'AI_MODEL=initial-model\n' > "$fixture/.env"
run_deploy
grep -Eq '^JWT_SECRET=[0-9a-f]{64}$' "$env_file"
grep -Eq '^POSTGRES_PASSWORD=[0-9a-f]{32}$' "$env_file"
postgres_password="$(sed -n 's/^POSTGRES_PASSWORD=//p' "$env_file")"
grep -Fxq "DATABASE_URL=postgres://app:$postgres_password@postgres:5432/app?sslmode=disable" "$env_file"
grep -q '^Admin login:' "$fixture/output"
grep -E '^(JWT_SECRET|POSTGRES_PASSWORD|DATABASE_URL)=' "$env_file" > "$fixture/credentials"
touch "$SERVER_HOME/has-pgdata"

# Simulate a stale URL in a file written by the previous deploy.
sed 's|^DATABASE_URL=.*|DATABASE_URL=postgres://app:stale@postgres:5432/app?sslmode=disable|' "$env_file" > "$fixture/stale-env"
mv "$fixture/stale-env" "$env_file"
printf 'AI_MODEL=new-model\n' > "$fixture/.env"
run_deploy
grep -E '^(JWT_SECRET|POSTGRES_PASSWORD|DATABASE_URL)=' "$env_file" | diff "$fixture/credentials" -
grep -Fxq 'AI_MODEL=new-model' "$env_file"
if grep -q '^Admin login:' "$fixture/output"; then
  echo "Redeploy printed a password for an existing admin." >&2
  exit 1
fi

rm "$SERVER_HOME/compose-started" "$SERVER_HOME/files-shipped"
cp "$env_file" "$fixture/broken-env"
printf 'POSTGRES_PASSWORD=duplicate\n' >> "$fixture/broken-env"
cp "$fixture/broken-env" "$env_file"
if run_deploy; then
  echo "Deploy accepted a duplicate PostgreSQL password." >&2
  exit 1
fi
grep -Fq 'one non-empty JWT_SECRET and POSTGRES_PASSWORD' "$fixture/output"
cmp "$env_file" "$fixture/broken-env"
test ! -e "$SERVER_HOME/compose-started"
test ! -e "$SERVER_HOME/files-shipped"

rm "$env_file"
if run_deploy; then
  echo "Deploy generated credentials for an existing volume." >&2
  exit 1
fi
grep -Fq 'missing for the existing PostgreSQL volume' "$fixture/output"
test ! -e "$env_file"
test ! -e "$SERVER_HOME/compose-started"
test ! -e "$SERVER_HOME/files-shipped"
