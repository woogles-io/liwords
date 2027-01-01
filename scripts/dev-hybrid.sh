#!/usr/bin/env bash
# Runs the entire hybrid dev stack in a single terminal:
#   - docker services (postgres, redis/valkey, NATS) via dc-local-services.yml
#   - the liwords API server (go)
#   - the socket server (go)
#   - the frontend dev server (rsbuild, port 3000)
#   - optionally, the macondo bot (pass --bot)
#   - optionally, ClickHouse, for the stats pages (pass --stats)
#   - optionally, MinIO, for uploads and game archives (pass --s3)
#
# While it runs, press a key to rebuild and restart one server after changing
# its code: r for the api, s for the socket server, b for the bot. If the build
# fails, the old one keeps running. The frontend reloads by itself.
#
# Ctrl-C stops the local processes. The docker services are left running, for a
# quicker restart; pass --stop-docker to stop them too.
#
# Pass --quiet to leave debug and info lines out of the servers' logs.
set -euo pipefail

cd "$(dirname "$0")/.."

if [[ ! -f local.env ]]; then
  echo "local.env not found." >&2
  echo "Copy local_skeleton.env to local.env and adjust the _PATH variables first." >&2
  exit 1
fi
source local.env

# What a development server needs, if local.env doesn't say.
export RUN_MIGRATIONS="${RUN_MIGRATIONS:-1}"
export SKIP_EMAIL_VERIFICATION="${SKIP_EMAIL_VERIFICATION:-1}"
# No Jaeger here to send traces to.
export OTEL_TRACES_SAMPLER="${OTEL_TRACES_SAMPLER:-always_off}"
# dc-local-services.yml publishes postgres and redis on the ports that
# local.env has them on.
export DB_PORT="${DB_PORT:-5432}"
REDIS_PORT="$(sed -nE 's#^rediss?://[^/]*:([0-9]+)(/.*)?$#\1#p' <<<"${REDIS_URL:-}")"
export REDIS_PORT="${REDIS_PORT:-6379}"

WITH_BOT=0
STOP_DOCKER=0
QUIET=0
PROFILES=()
SERVICES=(nats redis db)
for arg in "$@"; do
  case "$arg" in
    --bot) WITH_BOT=1 ;;
    --stop-docker) STOP_DOCKER=1 ;;
    --quiet) QUIET=1 ;;
    --stats)
      PROFILES+=(--profile stats)
      SERVICES+=(clickhouse)
      export CLICKHOUSE_ADDR=localhost:19000
      export CLICKHOUSE_WRITER_USER=default CLICKHOUSE_READER_USER=default
      ;;
    --s3)
      PROFILES+=(--profile s3)
      SERVICES+=(minio createbuckets)
      export USE_MINIO_S3=1 MINIO_S3_ENDPOINT=http://localhost:9000
      export AWS_REGION=us-east-2 AWS_ACCESS_KEY_ID=liwords AWS_SECRET_ACCESS_KEY=liwords-pass
      export AVATAR_UPLOAD_BUCKET=woogles-uploads
      export IDENTITY_VERIFICATION_UPLOAD_BUCKET=woogles-verifications
      export GAMEHISTORY_UPLOAD_BUCKET=woogles-gamehistories
      export ANALYSIS_UPLOAD_BUCKET=woogles-analyses
      ;;
    *) echo "unknown argument: $arg (supported: --bot, --stats, --s3, --quiet, --stop-docker)" >&2; exit 1 ;;
  esac
done

if [[ "$WITH_BOT" == 1 ]]; then
  if [[ ! -d ../macondo ]]; then
    echo "--bot requires the macondo repo checked out next to liwords." >&2
    exit 1
  fi
  if ! command -v zig >/dev/null; then
    echo "--bot requires zig, to build macondo's engine (see the bot service in docker-compose.yml for the version)." >&2
    exit 1
  fi
fi

if ! docker info >/dev/null 2>&1; then
  echo "Docker isn't running. Start Docker Desktop first." >&2
  exit 1
fi
for port in 3000 8001 8087; do
  if lsof -nP -iTCP:$port -sTCP:LISTEN >/dev/null 2>&1; then
    echo "Port $port is in use, maybe by another copy of this script:" >&2
    lsof -nP -iTCP:$port -sTCP:LISTEN >&2
    exit 1
  fi
done

compose() {
  # (The odd expansion is for macOS's bash 3, where an empty array is unset.)
  docker compose -f dc-local-services.yml ${PROFILES[@]+"${PROFILES[@]}"} "$@"
}

BIN="$(mktemp -d)"
TTY_SETTINGS=""

# Runs however the script ends: Ctrl-C, a closed terminal, or a failed first build.
cleanup() {
  trap - EXIT
  # A second Ctrl-C must not leave this half done.
  trap '' INT TERM HUP
  if [[ -n "$TTY_SETTINGS" ]]; then
    stty "$TTY_SETTINGS" || true
  fi
  echo
  echo "==> Stopping the api, socket and frontend (this can take 10 seconds)..."
  # Our whole process group: those, the bot, and the sed labelers.
  kill 0
  # The api finishes what it is doing first, which needs the docker services.
  for _ in $(seq 1 20); do
    pgrep -f "$BIN/" >/dev/null || break
    sleep 0.5
  done
  pkill -KILL -f "$BIN/" || true
  rm -rf "$BIN"
  if [[ "$STOP_DOCKER" == 1 ]]; then
    echo "==> Stopping docker services..."
    compose stop "${SERVICES[@]}"
  else
    echo "==> Docker services left running."
  fi
  echo "==> Done."
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP

echo "==> Starting docker services (${SERVICES[*]})..."
compose up -d "${SERVICES[@]}"

printf "==> Waiting for postgres to be ready"
until compose exec -T db pg_isready -U postgres -q 2>/dev/null; do
  printf "."
  sleep 1
done
echo " ready."

# The frontend's build tools are native programs. If node_modules was
# installed by the frontend container, they are Linux's: install this
# machine's instead.
if ! (cd liwords-ui && node -e 'require("@rspack/binding")') 2>/dev/null; then
  echo "==> Installing frontend dependencies for this machine..."
  (cd liwords-ui && npm ci)
fi

CYAN=$'\033[36m'; MAGENTA=$'\033[35m'; YELLOW=$'\033[33m'; GREEN=$'\033[32m'; RESET=$'\033[0m'

# label puts a colored name before each line. A server's also go by --quiet.
label() { sed -e "s/^/$1 /"; }
label_server() {
  if [[ "$QUIET" == 1 ]]; then
    grep --line-buffered -vE '"level":"(debug|info)"' | label "$1"
  else
    label "$1"
  fi
}

# build makes a server's program, as a new file, so that the running one is not
# touched if this fails.
build() {
  echo "==> Building the $1..."
  case "$1" in
    api) go build -o "$BIN/api.new" ./cmd/liwords-api ;;
    socket) go build -o "$BIN/socket.new" ./cmd/socketsrv ;;
    bot)
      (cd ../macondo/zigcore && zig build -Doptimize=ReleaseFast) &&
        (cd ../macondo && go build -o "$BIN/bot.new" ./cmd/bot)
      ;;
  esac
}

# start runs what build made, and sets api_PID, socket_PID or bot_PID.
start() {
  mv "$BIN/$1.new" "$BIN/$1"
  case "$1" in
    api) "$BIN/api" </dev/null > >(label_server "${CYAN}[api]${RESET}   ") 2>&1 & ;;
    socket) "$BIN/socket" </dev/null > >(label_server "${MAGENTA}[socket]${RESET}") 2>&1 & ;;
    bot)
      # The lexica are liwords', and the strategy files macondo's.
      (cd ../macondo && MACONDO_NATS_URL="$NATS_URL" \
        MACONDO_ZIG_ENGINE="$PWD/zigcore/zig-out/bin/macondo-zig" \
        MACONDO_DATA_PATH="$BIN/bot-data" exec "$BIN/bot") \
        </dev/null > >(label_server "${GREEN}[bot]${RESET}   ") 2>&1 &
      ;;
  esac
  eval "$1_PID=$!"
}

restart() {
  local pid_var="$1_PID"
  local pid="${!pid_var}"
  if ! build "$1"; then
    echo "==> The build failed, so the $1 was not restarted."
    return
  fi
  if kill "$pid" 2>/dev/null; then
    echo "==> Stopping the old $1..."
  fi
  # It finishes what it is doing first, for up to 25 seconds.
  wait "$pid" 2>/dev/null || true
  start "$1"
  echo "==> The $1 was restarted."
}

SERVERS=(api socket)
if [[ "$WITH_BOT" == 1 ]]; then
  SERVERS+=(bot)
  mkdir "$BIN/bot-data"
  ln -s "$PWD"/data/* "$BIN/bot-data/"
  rm -f "$BIN/bot-data/strategy"
  ln -s "$(cd ../macondo && pwd)/data/strategy" "$BIN/bot-data/strategy"
fi

# Build one at a time, before anything runs: compiling everything at once is
# what takes the most memory.
for server in "${SERVERS[@]}"; do
  build "$server"
done
for server in "${SERVERS[@]}"; do
  start "$server"
done
(cd liwords-ui && npm start) </dev/null 2>&1 | label "${YELLOW}[fe]${RESET}    " &

KEYS="r restarts the api, s the socket server"
if [[ "$WITH_BOT" == 1 ]]; then
  KEYS="$KEYS, b the bot"
fi
echo "==> Woogles will be at http://localhost:3000 once the frontend compiles."

# Without a terminal there are no keys to press.
if [[ ! -t 0 ]]; then
  wait
  exit
fi

echo "==> Keys: $KEYS. Ctrl-C stops everything."
REPORTED=""
# Have the terminal give each key as it is pressed, or nothing after 2 seconds.
# (Not `read -t`: in macOS's bash 3, a Ctrl-C during one leaves its alarm set,
# and if that goes off before the cleanup is done, bash hangs.)
TTY_SETTINGS="$(stty -g)"
stty -icanon -echo min 0 time 20
while true; do
  key="$(dd bs=1 count=1 2>/dev/null || true)"
  case "$key" in
    r) restart api ;;
    s) restart socket ;;
    b) if [[ "$WITH_BOT" == 1 ]]; then restart bot; fi ;;
    "") ;;
    *) echo "==> Keys: $KEYS. Ctrl-C stops everything." ;;
  esac
  # Say so, once, when a server stops by itself.
  for server in "${SERVERS[@]}"; do
    pid_var="${server}_PID"
    pid="${!pid_var}"
    if ! kill -0 "$pid" 2>/dev/null && [[ "$REPORTED" != *" $pid "* ]]; then
      REPORTED="$REPORTED $pid "
      case "$server" in
        api) key=r ;;
        socket) key=s ;;
        bot) key=b ;;
      esac
      echo "==> The $server stopped. Its log above may say why. Press $key to start it again."
    fi
  done
done
