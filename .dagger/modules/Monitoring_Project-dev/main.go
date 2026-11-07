package monitoring_project_dev
//package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"dagger/monitoring-project-dev/internal/dagger" // <-- Оставь строку импорта из сгенерированного main.go!
)


// Оставь имя структуры таким, каким его создал dagger module init go
type MonitoringProjectDev struct{}

func (m *MonitoringProjectDev) baseContainer(source *dagger.Directory, socket *dagger.Socket) *dagger.Container {
	return dag.Container().
		From("docker:27-cli").
		WithUnixSocket("/var/run/docker.sock", socket).
		WithMountedDirectory("/workspace", source).
		WithWorkdir("/workspace").
		WithEnvVariable("CACHEBUSTER", time.Now().String())
}

// DeployApp поднимает MariaDB и Uptime Kuma, связывает их и ждет готовности
func (m *MonitoringProjectDev) DeployApp(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
) (string, error) {
	ctr := m.baseContainer(source, socket).
		WithExec([]string{
			"sh", "-c",
			"docker network create monitoring-net 2>/dev/null || true && " +
				"docker compose -f docker-compose.app.yml up -d --wait",
		})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("ошибка при развертывании приложения: %w", err)
	}
	return fmt.Sprintf("Слой приложения (MariaDB + Uptime Kuma) успешно запущен:\n%s", out), nil
}

// DeployMonitoring поднимает стек Prometheus, Grafana и экспортеров
func (m *MonitoringProjectDev) DeployMonitoring(
	ctx context.Context,
	// +defaultPath="/"
	source *dagger.Directory,
	socket *dagger.Socket,
) (string, error) {
	ctr := m.baseContainer(source, socket).
		WithExec([]string{
			"sh", "-c",
			"docker network create monitoring-net 2>/dev/null || true && " +
				"docker compose -f docker-compose.monitoring.yml up -d",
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
	// +default="admin"
	grafanaPassword string,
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

	script := fmt.Sprintf(`
set -e
echo "Ожидание готовности Grafana API..."
for i in $(seq 1 30); do
  if docker run --rm --network monitoring-net curlimages/curl:latest -s -f http://grafana:3000/api/health >/dev/null; then
    echo "Grafana API доступна!"
    break
  fi
  sleep 2
done

echo "Настройка Data Source (Prometheus)..."
docker run --rm --network monitoring-net curlimages/curl:latest -s -X POST \
  -H "Content-Type: application/json" \
  -u "admin:%s" \
  -d '%s' \
  http://grafana:3000/api/datasources || true

echo ""
echo "Загрузка дашборда kuma-monitoring..."
docker run --rm -i --network monitoring-net curlimages/curl:latest -s -X POST \
  -H "Content-Type: application/json" \
  -u "admin:%s" \
  -d @- \
  http://grafana:3000/api/dashboards/db << 'EOF'
%s
EOF
echo ""
`, grafanaPassword, datasourcePayload, grafanaPassword, string(payloadBytes))

	ctr := m.baseContainer(source, socket).
		WithExec([]string{"sh", "-c", script})

	out, err := ctr.Stdout(ctx)
	if err != nil {
		return "", fmt.Errorf("ошибка настройки Grafana: %w", err)
	}

	return fmt.Sprintf("Grafana успешно сконфигурирована:\n%s", out), nil
}
