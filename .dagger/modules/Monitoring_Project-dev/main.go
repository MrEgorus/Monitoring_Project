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

func (m *MonitoringProjectDev) BootstrapGalera(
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

	script := `
set -eu

docker info >/dev/null

lock_id=$(docker create \
  --name monitoring-galera-deploy-lock \
  --entrypoint /bin/true docker:27-cli)
trap 'docker rm "$lock_id" >/dev/null' EXIT

docker network inspect monitoring-net >/dev/null 2>&1 ||
  docker network create monitoring-net

for node in mariadb-node1 mariadb-node2 mariadb-node3; do
  if docker container inspect "$node" >/dev/null 2>&1; then
    printf 'Bootstrap запрещён: контейнер %s уже существует.\n' "$node" >&2
    exit 1
  fi
done

for node in mariadb-node1 mariadb-node2 mariadb-node3; do
  if ! docker compose -f docker-compose.app.yml run \
    --rm --no-deps -T --entrypoint sh "$node" -ec \
    'first_entry=$(find /var/lib/mysql -mindepth 1 -maxdepth 1 -print -quit); test -z "$first_entry"'; then
    printf 'Bootstrap запрещён: пустой datadir %s не подтверждён.\n' "$node" >&2
    exit 1
  fi
done

docker compose -f docker-compose.app.yml up \
  --no-start --no-deps --no-recreate mariadb-node1

docker cp /tmp/galera-bootstrap.once \
  mariadb-node1:/run/galera-bootstrap.once

docker compose -f docker-compose.app.yml up \
  -d --no-deps --no-recreate --wait --wait-timeout 300 mariadb-node1

docker exec mariadb-node1 mariadb \
  --defaults-extra-file=/var/lib/mysql/.my-healthcheck.cnf \
  --batch \
  --execute="SHOW GLOBAL STATUS WHERE Variable_name IN ('wsrep_cluster_size', 'wsrep_cluster_status', 'wsrep_ready', 'wsrep_local_state_comment');"
`

	ctr = ctr.
		WithNewFile("/tmp/galera-bootstrap.once", "").
		WithExec([]string{"sh", "-c", script})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("bootstrap Galera прерван: %w", err)
	}

	return fmt.Sprintf("Bootstrap первой ноды завершён:\n%s", out), nil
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
  for node in $nodes; do
    if docker container inspect "$node" >/dev/null 2>&1; then
      printf 'Primary не найдена, но контейнер %s существует. Требуется восстановление или явный сброс.\n' "$node" >&2
      exit 1
    fi
  done

  for node in $nodes; do
    if ! docker compose -f docker-compose.app.yml run \
      --rm --no-deps -T --entrypoint sh "$node" -ec \
      'first_entry=$(find /var/lib/mysql -mindepth 1 -maxdepth 1 -print -quit); test -z "$first_entry"'; then
      printf 'Bootstrap запрещён: пустой datadir %s не подтверждён.\n' "$node" >&2
      exit 1
    fi
  done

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

	time.Sleep(15 * time.Second)
	// 2. Стек мониторинга (Prometheus + Grafana + Exporters)
	monOut, err := m.DeployMonitoring(ctx, source, socket, hostDir, cacheBust)
	if err != nil {
		return "", fmt.Errorf("шаг DeployMonitoring прерван: %w", err)
	}
	report.WriteString(monOut + "\n\n")

	time.Sleep(15 * time.Second)
	// 3. Автоконфигурация Grafana через API
	grafOut, err := m.ConfigureGrafana(ctx, source, socket, hostDir, grafanaPassword, cacheBust)
	if err != nil {
		return "", fmt.Errorf("шаг ConfigureGrafana прерван: %w", err)
	}
	report.WriteString(grafOut + "\n")

	report.WriteString("Все компоненты успешно развернуты и сконфигурированы.")
	return report.String(), nil
}
