#!/usr/bin/env bash
set -euo pipefail

# Останавливает node_exporter хоста macOS и снимает launchd-автозапуск,
# чтобы экспортёр жил только вместе со стеком мониторинга.

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

NODE_EXPORTER_PID_FILE="${NODE_EXPORTER_PID_FILE:-${PROJECT_ROOT}/.node_exporter.pid}"

C_BLUE="\033[34m"; C_GREEN="\033[32m"; C_YELLOW="\033[33m"; C_RESET="\033[0m"
log_info() { echo -e "${C_BLUE}[INFO]${C_RESET} $*"; }
log_ok()   { echo -e "${C_GREEN}[SUCCESS]${C_RESET} $*"; }
log_warn() { echo -e "${C_YELLOW}[WARN]${C_RESET} $*"; }

if [ -f "${NODE_EXPORTER_PID_FILE}" ]; then
  pid="$(cat "${NODE_EXPORTER_PID_FILE}")"

  if ps -o command= -p "${pid}" 2>/dev/null | grep -q node_exporter; then
    if kill "${pid}" 2>/dev/null; then
      log_ok "node_exporter хоста остановлен (pid ${pid})"
    else
      log_warn "не удалось остановить node_exporter (pid ${pid})"
    fi
  elif kill -0 "${pid}" 2>/dev/null; then
    # PID переиспользован другим процессом — чужой процесс не трогаем
    log_warn "pid ${pid} принадлежит другому процессу, пропускаем kill"
  else
    log_info "node_exporter (pid ${pid}) уже не работает"
  fi

  rm -f "${NODE_EXPORTER_PID_FILE}"
else
  if pkill -x node_exporter 2>/dev/null; then
    log_ok "node_exporter хоста остановлен (найден по имени процесса)"
  else
    log_info "node_exporter хоста не был запущен"
  fi
fi

# Снимаем регистрацию launchd: иначе экспортёр снова станет постоянным
if command -v brew >/dev/null 2>&1; then
  brew services stop node_exporter >/dev/null 2>&1 || true
fi
