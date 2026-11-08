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
TARGET_CONTAINER="${1:-mariadb}"
DOWN_PAUSE_SECONDS="${PAUSE_SECONDS:-30}"

C_BLUE="\033[34m"
C_GREEN="\033[32m"
C_RED="\033[31m"
C_YELLOW="\033[33m"
C_RESET="\033[0m"

log_info() { echo -e "${C_BLUE}[INFO]${C_RESET} $*"; }
log_ok()   { echo -e "${C_GREEN}[SUCCESS]${C_RESET} $*"; }
log_warn() { echo -e "${C_YELLOW}[WAIT]${C_RESET} $*"; }
log_err()  { echo -e "${C_RED}[ERROR]${C_RESET} $*" >&2; }

# Определение проверяемой метрики в зависимости от целевого контейнера
if [ "${TARGET_CONTAINER}" = "mariadb" ]; then
  METRIC_NAME="mysql_up"
else
  # Для Uptime Kuma доступность проверяется через Blackbox exporter (probe_success)
  METRIC_NAME="probe_success{instance=\"http://uptime-kuma:3001\"}"
fi

query_grafana_metric() {
  local expr="$1"
  local url="${GRAFANA_URL}/api/datasources/proxy/uid/prometheus/api/v1/query"

  local http_response
  http_response=$(curl -s -w "\n%{http_code}" -u "${GRAFANA_USER}:${GRAFANA_PASS}" \
    -G --data-urlencode "query=${expr}" "${url}")

  local http_code
  http_code=$(echo "${http_response}" | tail -n1)
  local response_body
  response_body=$(echo "${http_response}" | sed '$d')

  if [ "${http_code}" = "401" ]; then
    log_err "Ошибка авторизации в Grafana (HTTP 401). Проверьте пользователя/пароль."
    exit 1
  fi

  if [ "${http_code}" != "200" ]; then
    log_err "Grafana API вернула HTTP ${http_code}: ${response_body}"
    return 1
  fi

  echo "${response_body}" | jq -r '.data.result[0].value[1] // empty' 2>/dev/null || true
}

wait_grafana_status() {
  local expected="$1"
  local max_attempts="$2"
  local delay="$3"
  local state_desc="$4"
  local attempt=1

  log_info "Ожидание в Grafana: ${state_desc} (${METRIC_NAME} == ${expected})..."
  while [ "${attempt}" -le "${max_attempts}" ]; do
    local val
    val="$(query_grafana_metric "${METRIC_NAME}")"

    if [ "${val}" = "${expected}" ]; then
      log_ok "Статус зафиксирован: ${METRIC_NAME} = ${val} (попытка ${attempt}/${max_attempts})"
      return 0
    fi

    log_warn "Попытка ${attempt}/${max_attempts}: текущее в Grafana '${val:-нет данных}', ожидается '${expected}'. Пауза ${delay}с..."
    sleep "${delay}"
    attempt=$((attempt + 1))
  done

  log_err "Таймаут: статус в Grafana не изменился на '${expected}' за $((max_attempts * delay))с."
  return 1
}

# --- ШАГ 1: Проверка исходного состояния системы ---
log_info "=== Шаг 1: Проверка исходного состояния контейнера ${TARGET_CONTAINER} ==="
if ! docker ps --filter "name=^/${TARGET_CONTAINER}$" --format '{{.Names}}' | grep -q "^${TARGET_CONTAINER}$"; then
  log_err "Контейнер ${TARGET_CONTAINER} не запущен."
  exit 1
fi
wait_grafana_status "1" 15 2 "Сервис ЗДОРОВ (UP)"

# --- ШАГ 2: Остановка сервиса по ТЗ (docker stop) ---
log_info "=== Шаг 2: Остановка контейнера ${TARGET_CONTAINER} через 'docker stop' ==="
docker stop "${TARGET_CONTAINER}"

# --- ШАГ 3: Валидация перехода статуса в DOWN (Все Плохо) ---
log_info "=== Шаг 3: Проверка фиксации сбоя в Grafana (Все Плохо / DOWN) ==="
wait_grafana_status "0" 25 2 "Переход в аварийный статус (DOWN)"

# --- ШАГ 4: Пауза для ручного осмотра в браузере ---
echo ""
log_info "=================================================================="
log_info " СЕРВИС ОСТАНОВЛЕН. Перейдите в Grafana: ${GRAFANA_URL}"
log_info " Проверьте красный статус плашки и провал графиков."
log_info "=================================================================="
for (( i=DOWN_PAUSE_SECONDS; i>0; i-- )); do
  printf "\r${C_YELLOW}[ОЖИДАНИЕ]${C_RESET} До автозапуска контейнера осталось: %2d с... " "$i"
  sleep 1
done
echo -e "\n"

# --- ШАГ 5: Запуск сервиса обратно ---
log_info "=== Шаг 5: Восстановление сервиса (docker start ${TARGET_CONTAINER}) ==="
docker start "${TARGET_CONTAINER}"

# --- ШАГ 6: Валидация возврата в здоровый статус ---
log_info "=== Шаг 6: Проверка возврата дашборда Grafana в норму (UP) ==="
wait_grafana_status "1" 30 2 "Возврат в нормальный статус (UP)"

echo ""
log_ok "=== Chaos Testing завершен успешно: авария и восстановление подтверждены! ==="
