package monitoring_project_dev

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"strings"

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

	ctr = ctr.WithExec([]string{
		"sh", "-c",
		"docker network create monitoring-net 2>/dev/null || true && " +
			"docker compose -f docker-compose.app.yml up -d --force-recreate --wait",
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

	// 2. Стек мониторинга (Prometheus + Grafana + Exporters)
	monOut, err := m.DeployMonitoring(ctx, source, socket, hostDir, cacheBust)
	if err != nil {
		return "", fmt.Errorf("шаг DeployMonitoring прерван: %w", err)
	}
	report.WriteString(monOut + "\n\n")
	

	// 3. Автоконфигурация Grafana через API
	grafOut, err := m.ConfigureGrafana(ctx, source, socket, hostDir, grafanaPassword, cacheBust)
	if err != nil {
		return "", fmt.Errorf("шаг ConfigureGrafana прерван: %w", err)
	}
	report.WriteString(grafOut + "\n")

	// Пауза 15 секунд: даем Prometheus время выполнить 2 цикла сбора (scrape) для функций rate()
	time.Sleep(15 * time.Second)

	report.WriteString("Все компоненты успешно развернуты и сконфигурированы.")
	return report.String(), nil
}
