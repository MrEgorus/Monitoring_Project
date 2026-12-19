#!/usr/bin/env bash
set -euo pipefail

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ -f "${PROJECT_ROOT}/.env" ]; then
  set -a
  # shellcheck source=/dev/null
  source "${PROJECT_ROOT}/.env"
  set +a
fi

GRAFANA_URL="${GRAFANA_URL:-http://localhost:3000}"
GRAFANA_USER="${GF_ADMIN_USER:-admin}"
GRAFANA_PASS="${GF_SECURITY_ADMIN_PASSWORD:-admin}"
SCENARIO="${1:-}"
DOWN_PAUSE_SECONDS="${PAUSE_SECONDS:-30}"

HEALTHY_EXPR='sum(mysql_up{job="mariadb"} * mysql_global_status_wsrep_ready{job="mariadb"} * (mysql_global_status_wsrep_local_state{job="mariadb"} == bool 4) * mysql_global_status_wsrep_cluster_status{job="mariadb"}) or vector(0)'
KUMA_METRIC='probe_success{instance="http://uptime-kuma:3001"}'

C_BLUE="\033[34m"; C_GREEN="\033[32m"; C_RED="\033[31m"; C_YELLOW="\033[33m"; C_RESET="\033[0m"
log_info() { echo -e "${C_BLUE}[INFO]${C_RESET} $*"; }
log_ok()   { echo -e "${C_GREEN}[SUCCESS]${C_RESET} $*"; }
log_warn() { echo -e "${C_YELLOW}[WAIT]${C_RESET} $*"; }
log_err()  { echo -e "${C_RED}[ERROR]${C_RESET} $*" >&2; }

query_grafana_metric() {
  local expr="$1"
  local url="${GRAFANA_URL}/api/datasources/proxy/uid/prometheus/api/v1/query"
  local http_response http_code response_body
  http_response=$(curl -s -w "\n%{http_code}" -u "${GRAFANA_USER}:${GRAFANA_PASS}" \
    -G --data-urlencode "query=${expr}" "${url}")
  http_code=$(echo "${http_response}" | tail -n1)
  response_body=$(echo "${http_response}" | sed '$d')
  if [ "${http_code}" = "401" ]; then
    log_err "Ошибка авторизации в Grafana (HTTP 401)."
    exit 1
  fi
  if [ "${http_code}" != "200" ]; then
    log_err "Grafana API вернула HTTP ${http_code}: ${response_body}"
    return 1
  fi
  echo "${response_body}" | jq -r '.data.result[0].value[1] // empty' 2>/dev/null || true
}

wait_metric() {
  local expr="$1" expected="$2" max_attempts="$3" delay="$4" desc="$5"
  local attempt=1 val
  log_info "Ожидание в Grafana: ${desc} (== ${expected})..."
  while [ "${attempt}" -le "${max_attempts}" ]; do
    val="$(query_grafana_metric "${expr}")"
    if [ "${val}" = "${expected}" ]; then
      log_ok "Зафиксировано: ${desc} = ${val} (попытка ${attempt}/${max_attempts})"
      return 0
    fi
    log_warn "Попытка ${attempt}/${max_attempts}: сейчас '${val:-нет данных}', ожидается '${expected}'. Пауза ${delay}с..."
    sleep "${delay}"
    attempt=$((attempt + 1))
  done
  log_err "Таймаут: ${desc} не достиг '${expected}' за $((max_attempts * delay))с."
  return 1
}

require_running() {
  local name="$1"
  if ! docker ps --filter "name=^/${name}$" --format '{{.Names}}' | grep -q "^${name}$"; then
    log_err "Контейнер ${name} не запущен."
    exit 1
  fi
}

# Внезапная смерть процесса. `docker kill` авто-рестарт НЕ вызывает: Docker
# трактует остановку через API как намеренную (RestartCount не растёт).
# `kill -9 1` изнутри контейнера тоже бесполезен: ядро игнорирует SIGKILL
# для init PID-namespace. Поэтому SIGKILL шлём из namespace хоста VM —
# это настоящий крах процесса, на который срабатывает restart-policy.
crash_container() {
  local name="$1" vm_pid
  vm_pid="$(docker inspect -f '{{.State.Pid}}' "${name}")"
  log_info "SIGKILL процессу ${name} (pid ${vm_pid} внутри VM) из namespace хоста"
  docker run --rm --pid=host alpine sh -c "kill -9 ${vm_pid}"
}

wait_container_restarted() {
  local name="$1" restarts_before="$2" max_attempts="$3" delay="$4"
  local attempt=1 status restarts
  log_info "Ожидание авто-перезапуска ${name} (RestartCount > ${restarts_before})..."
  while [ "${attempt}" -le "${max_attempts}" ]; do
    status="$(docker inspect -f '{{.State.Status}}' "${name}")"
    restarts="$(docker inspect -f '{{.RestartCount}}' "${name}")"
    if [ "${status}" = "running" ] && [ "${restarts}" -gt "${restarts_before}" ]; then
      log_ok "${name} поднят restart-policy сам: RestartCount ${restarts_before} → ${restarts} (попытка ${attempt}/${max_attempts})"
      return 0
    fi
    log_warn "Попытка ${attempt}/${max_attempts}: status=${status}, restarts=${restarts}. Пауза ${delay}с..."
    sleep "${delay}"
    attempt=$((attempt + 1))
  done
  log_err "Таймаут: ${name} не перезапустился автоматически за $((max_attempts * delay))с."
  return 1
}

pause_for_view() {
  echo ""
  log_info "=================================================================="
  log_info " Авария зафиксирована. Откройте Grafana: ${GRAFANA_URL}"
  log_info " Проверьте красный статус плашек и провал графиков."
  log_info "=================================================================="
  for (( i=DOWN_PAUSE_SECONDS; i>0; i-- )); do
    printf "\r${C_YELLOW}[ОЖИДАНИЕ]${C_RESET} До восстановления: %2d с... " "$i"
    sleep 1
  done
  echo -e "\n"
}

usage() {
  cat <<EOF
Использование: $(basename "$0") <сценарий>

Сценарии:
  kuma                Отказ Uptime Kuma.
                      Фаза 1: внезапный крах процесса (SIGKILL из namespace хоста VM) →
                      контейнер сам поднимается по restart-policy (проверяется RestartCount).
                      Фаза 2: docker pause → probe_success=0 («Все Плохо» в Grafana) →
                      docker unpause → probe_success=1.
  node1|node2|node3   Отказ одной ноды Galera: docker stop → mysql_up{instance}=0 и
                      Healthy Nodes 3→2, при этом сервис жив за счёт failover HAProxy →
                      docker start → возврат в кворум (Healthy Nodes=3).
  cluster             Потеря кворума: docker stop всех трёх нод → Healthy Nodes=0
                      («Все Плохо» по БД) → make deploy-app (recovery-ветка:
                      wsrep-recover → выбор max seqno → bootstrap) → Healthy Nodes=3.

Параметры через окружение:
  PAUSE_SECONDS=30    Пауза после фиксации аварии — время посмотреть «Все Плохо» в Grafana.
  GRAFANA_URL         Адрес Grafana (по умолчанию http://localhost:3000).
  GF_SECURITY_ADMIN_PASSWORD
                      Пароль admin для запросов к Grafana; берётся из .env проекта.

Требования: стенд поднят (make deploy-all), на хосте есть docker, curl, jq.
Состояние после сценариев: kuma и node* возвращают стенд в норму сами;
cluster восстанавливает кластер вызовом make deploy-app.

Пример: PAUSE_SECONDS=10 ./$(basename "$0") node2
EOF
}

case "${SCENARIO}" in
  ""|-h|--help|help)
    usage
    exit 0
    ;;

  kuma)
    log_info "=== Сценарий: отказ Uptime Kuma (restart-policy + наблюдаемость аварии) ==="
    require_running uptime-kuma
    wait_metric "${KUMA_METRIC}" 1 15 2 "Kuma ЗДОРОВ (UP)"

    # Фаза 1. Внезапный крах: контейнер должен подняться БЕЗ внешнего вмешательства.
    # Метрику здесь не проверяем — простой ~1с короче интервала скрейпа blackbox (2s),
    # Prometheus просто не успевает снять сэмпл. Доказательство — RestartCount.
    restarts_before="$(docker inspect -f '{{.RestartCount}}' uptime-kuma)"
    log_info "Фаза 1: внезапный крах процесса (RestartCount до аварии: ${restarts_before})"
    crash_container uptime-kuma
    wait_container_restarted uptime-kuma "${restarts_before}" 30 2
    restarts_after="$(docker inspect -f '{{.RestartCount}}' uptime-kuma)"
    log_ok "restart-policy (unless-stopped) вернула сервис сама: RestartCount ${restarts_before} → ${restarts_after}"
    wait_metric "${KUMA_METRIC}" 1 30 2 "Kuma снова UP после краха"

    # Фаза 2. Зависание процесса: авария длиннее интервала скрейпа, поэтому
    # «Все Плохо» гарантированно видно и в Grafana, и в метриках.
    log_info "Фаза 2: зависание процесса — docker pause uptime-kuma"
    docker pause uptime-kuma
    wait_metric "${KUMA_METRIC}" 0 20 2 "Kuma DOWN (Все Плохо)"
    pause_for_view
    log_info "Снимаем заморозку: docker unpause uptime-kuma"
    docker unpause uptime-kuma
    wait_metric "${KUMA_METRIC}" 1 30 2 "Kuma восстановлен (UP)"
    log_ok "=== Chaos (kuma) завершён: авто-восстановление после краха и авария в Grafana подтверждены ==="
    ;;

  node1|node2|node3)
    container="mariadb-${SCENARIO}"
    metric="mysql_up{instance=\"${container}\"}"
    log_info "=== Сценарий: отказ одной ноды Galera (${container}), кворум сохраняется ==="
    require_running "${container}"
    wait_metric "${metric}" 1 15 2 "${container} UP"
    wait_metric "${HEALTHY_EXPR}" 3 15 2 "Healthy Nodes = 3"
    log_info "Остановка: docker stop ${container}"
    docker stop "${container}"
    wait_metric "${metric}" 0 30 2 "${container} DOWN"
    wait_metric "${HEALTHY_EXPR}" 2 30 2 "Healthy Nodes = 2 (деградация, сервис жив)"
    log_info "HAProxy переключил writer на backup — Kuma продолжает работать."
    pause_for_view
    log_info "Возврат ноды: docker start ${container}"
    docker start "${container}"
    wait_metric "${metric}" 1 60 2 "${container} UP"
    wait_metric "${HEALTHY_EXPR}" 3 60 2 "Healthy Nodes = 3"
    log_ok "=== Chaos (${SCENARIO}) завершён: отказ ноды и возврат в кворум подтверждены ==="
    ;;

  cluster)
    log_info "=== Сценарий: потеря кворума (все 3 ноды), восстановление через deploy-app ==="
    for n in mariadb-node1 mariadb-node2 mariadb-node3; do require_running "$n"; done
    wait_metric "${HEALTHY_EXPR}" 3 15 2 "Healthy Nodes = 3"
    log_info "Остановка всех нод: docker stop mariadb-node1 mariadb-node2 mariadb-node3"
    docker stop mariadb-node1 mariadb-node2 mariadb-node3
    wait_metric "${HEALTHY_EXPR}" 0 40 2 "Healthy Nodes = 0 (Все Плохо по БД)"
    pause_for_view
    log_info "Восстановление кластера: make deploy-app (recovery-ветка)"
    make -C "${PROJECT_ROOT}" deploy-app
    wait_metric "${HEALTHY_EXPR}" 3 90 2 "Healthy Nodes = 3"
    log_ok "=== Chaos (cluster) завершён: потеря кворума и восстановление подтверждены ==="
    ;;

  *)
    log_err "Неизвестный сценарий: ${SCENARIO}"
    echo "" >&2
    usage >&2
    exit 1
    ;;
esac