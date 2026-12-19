package monitoring_project_dev

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dagger/monitoring-project-dev/internal/dagger"
)

type MonitoringProjectDev struct{}

func (m *MonitoringProjectDev) baseContainer(source *dagger.Directory, socket *dagger.Socket, hostDir string, cacheBust string) (*dagger.Container, error) {
	if hostDir == "" {
		return nil, fmt.Errorf("параметр hostDir не может быть пустым. Передайте абсолютный путь через --host-dir=\"$PWD\"")
	}

	ctr := dag.Container().
		From("docker:27-cli").
		WithUnixSocket("/var/run/docker.sock", socket).
		WithMountedDirectory(hostDir, source).
		WithWorkdir(hostDir)

	if cacheBust != "" {
		ctr = ctr.WithEnvVariable("CACHEBUSTER", cacheBust)
	} else {
		ctr = ctr.WithEnvVariable("CACHEBUSTER", time.Now().String())
	}

	return ctr, nil
}

// DeployApp поднимает MariaDB и Uptime Kuma, связывает их и ждет готовности
func (m *MonitoringProjectDev) DeployApp(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
	hostDir string,
	// Метка сброса кэша
	// +optional
	cacheBust string,
) (string, error) {
	ctr, err := m.baseContainer(source, socket, hostDir, cacheBust)
	if err != nil {
		return "", err
	}

	script := `
set -eu

nodes="mariadb-node1 mariadb-node2 mariadb-node3"

docker info >/dev/null

lock_id=$(docker create \
  --name monitoring-galera-deploy-lock \
  --entrypoint /bin/true docker:27-cli)
trap 'docker rm "$lock_id" >/dev/null' EXIT

docker network inspect monitoring-net >/dev/null 2>&1 ||
  docker network create monitoring-net

docker compose -f docker-compose.app.yml config --quiet

galera_ready() {
  result=$(timeout 10 docker exec "$1" mariadb \
    --defaults-extra-file=/etc/galera-healthcheck.cnf \
    --batch --skip-column-names \
    --execute="
      SELECT COUNT(*) = 3
      FROM information_schema.GLOBAL_STATUS
      WHERE
        (VARIABLE_NAME = 'WSREP_CLUSTER_STATUS' AND VARIABLE_VALUE = 'Primary')
        OR (VARIABLE_NAME = 'WSREP_LOCAL_STATE_COMMENT' AND VARIABLE_VALUE = 'Synced')
        OR (VARIABLE_NAME = 'WSREP_READY' AND VARIABLE_VALUE = 'ON');
    " 2>/dev/null) || return 1
  [ "$result" = 1 ]
}

for node in $nodes; do
  if [ "$(docker container inspect --format '{{.State.Paused}}' "$node" 2>/dev/null)" = true ]; then
    printf 'Деплой остановлен: %s на паузе, сначала docker unpause %s.\n' "$node" "$node" >&2
    exit 1
  fi
done

seed=
for node in $nodes; do
  if galera_ready "$node"; then
    seed=$node
    break
  fi
done



if [ -z "$seed" ]; then
  has_data=0
  for node in $nodes; do
    if ! docker compose -f docker-compose.app.yml run \
      --rm --no-deps -T --entrypoint sh "$node" -ec \
      'first_entry=$(find /var/lib/mysql -mindepth 1 -maxdepth 1 -print -quit); test -z "$first_entry"'; then
      has_data=1
    fi
  done

  if [ "$has_data" = 0 ]; then
    printf 'Первый запуск: bootstrap mariadb-node1...\n'

    docker compose -f docker-compose.app.yml up \
      --no-start --no-deps --no-recreate mariadb-node1

    marker=$(mktemp)
    docker cp "$marker" mariadb-node1:/run/galera-bootstrap.once
    rm "$marker"

    docker compose -f docker-compose.app.yml up \
      -d --no-deps --no-recreate --wait --wait-timeout 300 mariadb-node1

    seed=mariadb-node1
    if ! galera_ready "$seed"; then
      printf 'Bootstrap завершился без готовой Primary-ноды.\n' >&2
      exit 1
    fi
  else
    printf 'Primary не найдена, данные существуют. Восстановление кластера...\n'

    docker compose -f docker-compose.app.yml stop \
      mariadb-node1 mariadb-node2 mariadb-node3 || true

    best_node=
    best_seq=-1
    best_uuid=

    for node in $nodes; do
      out=$(timeout 120 docker compose -f docker-compose.app.yml run \
        --rm --no-deps -T --entrypoint sh "$node" -ec \
        'gosu mysql mariadbd --wsrep-recover 2>&1') || {
          printf 'wsrep-recover не удался на %s.\n' "$node" >&2
          exit 1
        }

      pos=$(printf '%s\n' "$out" |
        sed -n 's/.*Recovered position: \([0-9a-fA-F-]*\):\([0-9-]*\).*/\1 \2/p' |
        tail -n 1)
      uuid=$(printf '%s' "$pos" | cut -d' ' -f1)
      seq=$(printf '%s' "$pos" | cut -d' ' -f2)

      if [ -z "$uuid" ] || [ -z "$seq" ]; then
        printf 'Не удалось определить восстановленную позицию %s.\n' "$node" >&2
        exit 1
      fi

      if [ -n "$best_uuid" ] && [ "$uuid" != "$best_uuid" ]; then
        printf 'UUID нод различаются: восстановление запрещено.\n' >&2
        exit 1
      fi
      best_uuid=$uuid

      if [ "$seq" -gt "$best_seq" ]; then
        best_seq=$seq
        best_node=$node
      fi
    done

    if [ -z "$best_node" ] || [ "$best_seq" -lt 0 ]; then
      printf 'Не удалось выбрать ноду для восстановления.\n' >&2
      exit 1
    fi

    printf 'Восстановление из %s (seqno %s).\n' "$best_node" "$best_seq"

    docker compose -f docker-compose.app.yml run \
      --rm --no-deps  -T --entrypoint sh "$best_node" -ec \
      'gosu mysql sed -i "s/^safe_to_bootstrap: 0/safe_to_bootstrap: 1/" /var/lib/mysql/grastate.dat'

    docker compose -f docker-compose.app.yml up \
      --no-start --no-deps --no-recreate "$best_node"

    marker=$(mktemp)
    docker cp "$marker" "$best_node:/run/galera-bootstrap.once"
    rm "$marker"

    docker compose -f docker-compose.app.yml up \
      -d --no-deps --no-recreate --wait --wait-timeout 300 "$best_node"

    seed=$best_node
    if ! galera_ready "$seed"; then
      printf 'Восстановление завершилось без готовой Primary-ноды.\n' >&2
      exit 1
    fi
  fi
fi

printf 'Seed: %s\n' "$seed"

wait_ready() {
  deadline=$(( $(date +%s) + 300 ))

  until galera_ready "$1"; do
    if [ "$(date +%s)" -ge "$deadline" ]; then
      printf 'Не дождались готовности %s.\n' "$1" >&2
      return 1
    fi
    sleep 2
  done
}

cluster_ready() {
  for member in $nodes; do
    galera_ready "$member" || return 1

    size=$(timeout 10 docker exec "$member" mariadb \
      --defaults-extra-file=/etc/galera-healthcheck.cnf \
      --batch --skip-column-names \
      --execute="
        SELECT VARIABLE_VALUE
        FROM information_schema.GLOBAL_STATUS
        WHERE VARIABLE_NAME = 'WSREP_CLUSTER_SIZE';
      " 2>/dev/null) || return 1

    [ "$size" = 3 ] || return 1
  done
}

wait_cluster() {
  deadline=$(( $(date +%s) + 300 ))

  until cluster_ready; do
    if [ "$(date +%s)" -ge "$deadline" ]; then
      printf 'Не дождались трёх готовых нод Galera.\n' >&2
      return 1
    fi
    sleep 2
  done
}

for node in $nodes; do
  if [ "$node" = "$seed" ]; then
    continue
  fi

  wait_ready "$seed"

  printf 'Подключение ноды: %s\n' "$node"
  docker compose -f docker-compose.app.yml up \
    -d --no-deps --no-recreate --wait --wait-timeout 300 "$node"

  wait_ready "$node"
  wait_ready "$seed"
done

wait_cluster

for node in $nodes; do
  if [ "$node" = "$seed" ]; then
    continue
  fi

  printf 'Обновление ноды: %s\n' "$node"
  docker compose -f docker-compose.app.yml up \
    -d --no-deps --wait --wait-timeout 300 "$node"

  wait_cluster
done

printf 'Обновление seed: %s\n' "$seed"
docker compose -f docker-compose.app.yml up \
  -d --no-deps --wait --wait-timeout 300 "$seed"

wait_cluster
printf 'Galera готова: три ноды Primary / Synced.\n'
printf 'Запуск HAProxy...\n'
docker compose -f docker-compose.app.yml up \
  -d --no-deps --wait --wait-timeout 120 haproxy

printf 'Запуск Uptime Kuma...\n'
docker compose -f docker-compose.app.yml up \
  -d --no-deps --wait --wait-timeout 300 uptime-kuma
`

	ctr = ctr.WithExec([]string{"sh", "-c", script})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("ошибка при развертывании приложения: %w", err)
	}
	return fmt.Sprintf("Слой приложения (Galera + HAProxy + Uptime Kuma) готов:\n%s", out), nil
}

// DeployMonitoring поднимает стек Prometheus, Grafana и экспортеров
func (m *MonitoringProjectDev) DeployMonitoring(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
	hostDir string,
	// +optional
	cacheBust string,
) (string, error) {
	ctr, err := m.baseContainer(source, socket, hostDir, cacheBust)
	if err != nil {
		return "", err
	}

	ctr = ctr.WithExec([]string{
		"sh", "-c",
		"docker network create monitoring-net 2>/dev/null || true && " +
			"docker compose -f docker-compose.monitoring.yml up -d --force-recreate",
	})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("ошибка при развертывании мониторинга: %w", err)
	}
	return fmt.Sprintf("Стек мониторинга успешно запущен:\n%s", out), nil
}

// ConfigureGrafana через Grafana API накатывает Data Source Prometheus и дашборд
func (m *MonitoringProjectDev) ConfigureGrafana(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
	hostDir string,
	// +default="admin"
	grafanaPassword string,
	// +optional
	cacheBust string,
) (string, error) {
	dashboardRaw, err := source.File("configs/grafana/dashboards/dashboard.json").Contents(ctx)
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать dashboard.json: %w", err)
	}

	var dashObj map[string]interface{}
	if err := json.Unmarshal([]byte(dashboardRaw), &dashObj); err != nil {
		return "", fmt.Errorf("ошибка парсинга dashboard.json: %w", err)
	}
	dashObj["id"] = nil

	payloadMap := map[string]interface{}{
		"dashboard": dashObj,
		"overwrite": true,
	}
	payloadBytes, err := json.Marshal(payloadMap)
	if err != nil {
		return "", fmt.Errorf("ошибка сериализации payload дашборда: %w", err)
	}

	datasourcePayload := `{
		"name": "Prometheus",
		"type": "prometheus",
		"uid": "prometheus",
		"url": "http://prometheus:9090",
		"access": "proxy",
		"isDefault": true
	}`

	script := `
set -e
GF_PASS=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' grafana 2>/dev/null | grep '^GF_SECURITY_ADMIN_PASSWORD=' | cut -d= -f2-)
GF_PASS=${GF_PASS:-` + grafanaPassword + `}

echo "Ожидание готовности Grafana API..."
for i in $(seq 1 30); do
  if docker run --rm --network monitoring-net curlimages/curl:latest -s -f http://grafana:3000/api/health >/dev/null; then
    echo "Grafana API доступна!"
    break
  fi
  sleep 2
done

echo "Настройка Data Source (Prometheus)..."
cat /tmp/datasource.json | docker run --rm -i --network monitoring-net curlimages/curl:latest -s -X POST \
  -H "Content-Type: application/json" \
  -u "admin:${GF_PASS}" \
  -d @- \
  http://grafana:3000/api/datasources || true

echo ""
echo "Загрузка дашборда в Grafana..."
cat /tmp/dashboard.json | docker run --rm -i --network monitoring-net curlimages/curl:latest -s -X POST \
  -H "Content-Type: application/json" \
  -u "admin:${GF_PASS}" \
  -d @- \
  http://grafana:3000/api/dashboards/db
echo ""
`

	ctr, err := m.baseContainer(source, socket, hostDir, cacheBust)
	if err != nil {
		return "", err
	}

	ctr = ctr.
		WithNewFile("/tmp/datasource.json", datasourcePayload).
		WithNewFile("/tmp/dashboard.json", string(payloadBytes)).
		WithExec([]string{"sh", "-c", script})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("ошибка настройки Grafana: %w", err)
	}

	return fmt.Sprintf("Grafana успешно сконфигурирована:\n%s", out), nil
}

// DeployAll последовательно развертывает приложение, мониторинг и настраивает Grafana
func (m *MonitoringProjectDev) DeployAll(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
	hostDir string,
	// +default="admin"
	grafanaPassword string,
	// +optional
	cacheBust string,
) (string, error) {
	var report strings.Builder

	// 1. Слой приложения (MariaDB + Uptime Kuma)
	appOut, err := m.DeployApp(ctx, source, socket, hostDir, cacheBust)
	if err != nil {
		return "", fmt.Errorf("шаг DeployApp прерван: %w", err)
	}
	report.WriteString(appOut + "\n\n")

	//time.Sleep(5 * time.Second)
	// 2. Стек мониторинга (Prometheus + Grafana + Exporters)
	monOut, err := m.DeployMonitoring(ctx, source, socket, hostDir, cacheBust)
	if err != nil {
		return "", fmt.Errorf("шаг DeployMonitoring прерван: %w", err)
	}
	report.WriteString(monOut + "\n\n")

	time.Sleep(10 * time.Second)
	// 3. Автоконфигурация Grafana через API
	grafOut, err := m.ConfigureGrafana(ctx, source, socket, hostDir, grafanaPassword, cacheBust)
	if err != nil {
		return "", fmt.Errorf("шаг ConfigureGrafana прерван: %w", err)
	}
	report.WriteString(grafOut + "\n")

	// 4. Финальная валидация статуса всех систем (бонус ТЗ)
	validateScript := `
set -eu
apk add --no-cache jq >/dev/null 2>&1

CURL="docker run --rm --network monitoring-net curlimages/curl:latest"
fail=0

echo "Валидация: цели Prometheus..."
targets=$($CURL -sf http://prometheus:9090/api/v1/targets)
total=$(printf '%s' "$targets" | jq '[.data.activeTargets[] | select(.labels.job!="node-exporter")] | length')
up=$(printf '%s' "$targets" | jq '[.data.activeTargets[] | select(.labels.job!="node-exporter" and .health=="up")] | length')
host_up=$(printf '%s' "$targets" | jq '[.data.activeTargets[] | select(.labels.job=="node-exporter" and .health=="up")] | length')
printf 'Prometheus: %s/%s целей up (host node_exporter: %s)\n' "$up" "$total" "$host_up"
if [ "$host_up" -eq 0 ]; then
  echo "WARN: node_exporter хоста недоступен (включить: brew services start node_exporter) — панели Host resources будут пустые"
fi
if [ "$total" -eq 0 ] || [ "$up" != "$total" ]; then
  echo "FAIL: не все цели Prometheus up" >&2; fail=1
fi

echo "Валидация: Uptime Kuma..."
code=$($CURL -s -o /dev/null -w '%{http_code}' http://uptime-kuma:3001)
case "$code" in
  200|302) printf 'Kuma HTTP: %s OK\n' "$code" ;;
  *) echo "FAIL: Kuma HTTP %s\n" "$code" >&2; fail=1 ;;
esac

echo "Валидация: Grafana..."
gh=$($CURL -sf http://grafana:3000/api/health)
db=$(printf '%s' "$gh" | jq -r '.database')
if [ "$db" = ok ]; then
  echo "Grafana database: ok"
else
  echo "FAIL: Grafana database=$db" >&2; fail=1
fi

GF_PASS=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' grafana 2>/dev/null | grep '^GF_SECURITY_ADMIN_PASSWORD=' | cut -d= -f2-)
GF_PASS=${GF_PASS:-` + grafanaPassword + `}
if $CURL -sf -u "admin:${GF_PASS}" http://grafana:3000/api/dashboards/uid/kuma-monitoring >/dev/null; then
  echo "Дашборд kuma-monitoring: на месте"
else
  echo "FAIL: дашборд kuma-monitoring не найден" >&2; fail=1
fi

if [ "$fail" -ne 0 ]; then
  echo "Валидация провалена." >&2
  exit 1
fi
echo "Валидация пройдена: все системы в норме."
`

	valCtr, err := m.baseContainer(source, socket, hostDir, cacheBust)
	if err != nil {
		return "", err
	}
	valCtr = valCtr.WithExec([]string{"sh", "-c", validateScript})
	valOut, err := valCtr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("финальная валидация систем провалена: %w", err)
	}
	report.WriteString("Финальная валидация:\n" + valOut + "\n")

	report.WriteString("Все компоненты успешно развернуты и сконфигурированы.")
	return report.String(), nil
}

// Down останавливает оба слоя стека, сохраняя volumes (данные БД и Kuma)
func (m *MonitoringProjectDev) Down(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
	hostDir string,
) (string, error) {
	ctr, err := m.baseContainer(source, socket, hostDir, "")
	if err != nil {
		return "", err
	}

	script := `
set -eu

docker info >/dev/null

printf 'Остановка стека мониторинга...\n'
docker compose -f docker-compose.monitoring.yml down --remove-orphans

printf 'Остановка слоя приложения...\n'
docker compose -f docker-compose.app.yml down --remove-orphans

printf 'Все контейнеры остановлены. Volumes сохранены:\n'
docker volume ls --format '{{.Name}}' | grep -E '^(app_|monitoring_)' | sed 's/^/  /' || true
`

	ctr = ctr.WithExec([]string{"sh", "-c", script})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("ошибка при остановке стека: %w", err)
	}
	return fmt.Sprintf("Стек остановлен (данные сохранены):\n%s", out), nil
}

// Clean полностью очищает стенд: контейнеры, volumes (сброс данных) и сеть
func (m *MonitoringProjectDev) Clean(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
	hostDir string,
	// Подтверждение удаления volumes и сети
	// +optional
	confirm bool,
) (string, error) {
	if !confirm {
		return "", fmt.Errorf("clean удалит volumes (данные БД и Kuma) и сеть monitoring-net; для подтверждения передайте --confirm=true")
	}

	ctr, err := m.baseContainer(source, socket, hostDir, "")
	if err != nil {
		return "", err
	}

	script := `
set -eu

docker info >/dev/null

printf 'Удаление стека мониторинга вместе с volumes...\n'
docker compose -f docker-compose.monitoring.yml down -v --remove-orphans

printf 'Удаление слоя приложения вместе с volumes...\n'
docker compose -f docker-compose.app.yml down -v --remove-orphans

printf 'Удаление сети monitoring-net...\n'
docker network rm monitoring-net 2>/dev/null || true

printf 'Инфраструктура полностью очищена.\n'
`

	ctr = ctr.WithExec([]string{"sh", "-c", script})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("ошибка при очистке инфраструктуры: %w", err)
	}
	return fmt.Sprintf("Выполнена полная очистка стенда:\n%s", out), nil
}