#!/usr/bin/env bash
set -euo pipefail

# Поднимает node_exporter хоста macOS на время работы стека мониторинга.
# Dagger управляет хостом не может (работает в Linux-контейнере), поэтому
# жизненный цикл экспортёра живёт здесь, на хосте.

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

NODE_EXPORTER_PORT="${NODE_EXPORTER_PORT:-9100}"
NODE_EXPORTER_PID_FILE="${NODE_EXPORTER_PID_FILE:-${PROJECT_ROOT}/.node_exporter.pid}"
NODE_EXPORTER_LOG="${NODE_EXPORTER_LOG:-/tmp/monitoring-node_exporter.log}"
NODE_EXPORTER_BIN="${NODE_EXPORTER_BIN:-}"
READY_TIMEOUT_SECONDS="${READY_TIMEOUT_SECONDS:-10}"

C_BLUE="\033[34m"; C_GREEN="\033[32m"; C_RED="\033[31m"; C_RESET="\033[0m"
log_info() { echo -e "${C_BLUE}[INFO]${C_RESET} $*"; }
log_ok()   { echo -e "${C_GREEN}[SUCCESS]${C_RESET} $*"; }
log_err()  { echo -e "${C_RED}[ERROR]${C_RESET} $*" >&2; }

if [ -z "${NODE_EXPORTER_BIN}" ]; then
  brew_prefix="$(brew --prefix node_exporter 2>/dev/null || true)"
  if [ -n "${brew_prefix}" ]; then
    NODE_EXPORTER_BIN="${brew_prefix}/bin/node_exporter"
  fi
fi

if [ -z "${NODE_EXPORTER_BIN}" ] || [ ! -x "${NODE_EXPORTER_BIN}" ]; then
  log_err "node_exporter не найден. Установите: brew install node_exporter"
  exit 1
fi

url="http://localhost:${NODE_EXPORTER_PORT}/metrics"

if curl -s -o /dev/null "${url}"; then
  log_info "node_exporter хоста уже слушает :${NODE_EXPORTER_PORT}"
  exit 0
fi

nohup "${NODE_EXPORTER_BIN}" --web.listen-address=":${NODE_EXPORTER_PORT}" >"${NODE_EXPORTER_LOG}" 2>&1 &
pid=$!
echo "${pid}" >"${NODE_EXPORTER_PID_FILE}"

for (( i=0; i<READY_TIMEOUT_SECONDS; i++ )); do
  curl -s -o /dev/null "${url}" && break
  sleep 1
done

if curl -s -o /dev/null "${url}"; then
  log_ok "node_exporter хоста запущен (pid ${pid}, лог ${NODE_EXPORTER_LOG})"
else
  log_err "node_exporter не поднялся на :${NODE_EXPORTER_PORT} за ${READY_TIMEOUT_SECONDS}с, см. ${NODE_EXPORTER_LOG}"
  exit 1
fi
