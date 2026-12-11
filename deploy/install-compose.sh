#!/usr/bin/env bash
set -euo pipefail
umask 077

fail() { printf 'Deployment: %s\n' "$*" >&2; exit 1; }

if [[ "${1:-}" == --help ]]; then
    printf 'Usage: sudo bash deploy/install-compose.sh [compose-file] [project]\n'
    exit 0
fi
[[ $# -le 2 ]] || fail 'expected at most a Compose file and project name'
[[ "$(uname -s)" == Linux && "$EUID" -eq 0 ]] || fail 'run as root on a Linux host'
for command in docker python3 systemctl curl flock; do
    command -v "$command" >/dev/null || fail "$command is required"
done
[[ -d /run/systemd/system ]] || fail 'the host must use systemd'
[[ -z "${DOCKER_HOST:-}" && -z "${DOCKER_CONTEXT:-}" && "$(docker context show)" == default ]] ||
    fail 'use the default local Docker daemon'
[[ "$(docker info --format '{{json .SecurityOptions}}')" != *rootless* ]] ||
    fail 'the host updater requires rootful Docker'
docker compose version >/dev/null

scripts_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
base=$(realpath -e -- "${1:-docker-compose.yml}")
[[ -f "$base" && "$base" =~ ^/[a-zA-Z0-9_./-]+$ ]] ||
    fail 'use a Compose file path containing letters, digits, dots, underscores, or hyphens'
cd -- "$(dirname -- "$base")"
project=${2:-$(docker compose -f "$base" config --format json | python3 -c 'import json,sys; print(json.load(sys.stdin)["name"])')}
[[ "$project" =~ ^[a-z0-9][a-z0-9_-]*$ ]] || fail 'invalid Compose project name'
overlay="$PWD/compose.new-api-updater.yml"
program=/usr/local/bin/new-api-updater
backup=/usr/local/sbin/backup-new-api
unit=/etc/systemd/system/new-api-updater.service
socket=/var/lib/new-api-updater/socket/updater.sock
compose=(docker compose -p "$project" -f "$base")

exec 9>/run/lock/new-api-compose-install.lock
flock -n 9 || fail 'another New API deployment is already running'
work=$(mktemp -d)
installing=false
cleanup() {
    if "$installing"; then
        rm -f -- "$overlay" "$program" "$backup"
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
cat > "$work/service" <<EOF
[Unit]
Description=New API Compose updater
Requires=docker.service
After=docker.service

[Service]
ExecStartPre=/usr/bin/install -d -m 0700 ${socket%/*}
ExecStartPre=/usr/bin/rm -f $socket
ExecStart=$program -compose $base -project $project -backup $backup
Restart=on-failure

[Install]
WantedBy=multi-user.target
EOF

if [[ -e "$unit" ]]; then
    cmp -s "$unit" "$work/service" && [[ -f "$overlay" && -x "$program" && -x "$backup" ]] ||
        fail 'a different or incomplete host updater already exists'
else
    [[ ! -e "$overlay" && ! -e "$program" && ! -e "$backup" ]] ||
        fail 'updater files already exist; inspect the previous installation'
    [[ -z "$("${compose[@]}" ps --all --quiet new-api)" ]] ||
        fail 'use the documented activation procedure for an existing deployment'
    image=$("${compose[@]}" config --format json | python3 -c '
import json, sys
app = json.load(sys.stdin)["services"]["new-api"]
dsn = (app.get("environment", {}).get("SQL_DSN") or "").strip()
if not dsn or dsn.startswith("local"):
    sys.exit("server deployment requires a PostgreSQL or MySQL SQL_DSN")
if app.get("user") not in (None, "", "0", "0:0", "root", "root:root"):
    sys.exit("new-api must run as root inside the container to use the updater socket")
print(app.get("image", ""))
')
    [[ "$image" =~ ^ghcr\.io/yunshu-mi/new-api(:[a-zA-Z0-9_.-]+)?(@sha256:[a-f0-9]{64})?$ ]] ||
        fail 'configure a released ghcr.io/yunshu-mi/new-api image'
    NEW_API_COMPOSE_FILE="$base" NEW_API_COMPOSE_PROJECT="$project" python3 "$scripts_dir/backup-compose.py" check
    "${compose[@]}" pull
    docker run --rm --network none --pull never --entrypoint cat "$image" /new-api-updater > "$work/updater"
    test -s "$work/updater" || fail 'the configured image has no host updater'
    installing=true
    install -m 0755 "$work/updater" "$program"
    install -m 0700 "$scripts_dir/backup-compose.py" "$backup"
    "$program" -init -compose "$base" -project "$project"
    install -m 0644 "$work/service" "$unit"
    installing=false
fi

compose+=(-f "$overlay")
"${compose[@]}" config --quiet
systemctl daemon-reload
systemctl enable --now new-api-updater
for ((attempt = 0; attempt < 20; attempt++)); do
    if curl -fsS --max-time 2 --unix-socket "$socket" http://localhost/panel >/dev/null 2>&1; then
        break
    fi
    sleep 1
done
((attempt < 20)) || fail 'the host updater did not open its socket'
"${compose[@]}" up -d --no-recreate --no-build --pull never --wait --wait-timeout 120
"${compose[@]}" exec -T new-api sh -c '
    test -S "$NEW_API_UPDATER_SOCKET" &&
    wget -qO- http://127.0.0.1:3000/api/status
' | python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin)["success"] else 1)'
printf 'New API and its host updater are running.\n'
