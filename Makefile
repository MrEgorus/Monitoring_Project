.PHONY: deploy-app deploy-monitoring configure-grafana deploy-all

SOCKET ?= /var/run/docker.sock
HOST_DIR ?= $(PWD)
CACHE_BUST = $(shell date +%s%N)

deploy-app:
	dagger call deploy-app --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

deploy-monitoring:
	dagger call deploy-monitoring --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

configure-grafana:
	dagger call configure-grafana --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

deploy-all: deploy-app deploy-monitoring configure-grafana

#НЕ ИСПОЛЬЗОВАТЬ ПОКА ЧТО
export-dashboard:
	@echo "Выгрузка актуального дашборда из Grafana..."
	@curl -s -u "$(GRAFANA_USER):$(GRAFANA_PASS)" "$(GRAFANA_URL)/api/search?type=dash-db" | \
	python3 -c "import sys, json; items = json.load(sys.stdin); print(items[0]['uid'] if items else sys.exit('Дашборд не найден'))" | \
	xargs -I {} curl -s -u "$(GRAFANA_USER):$(GRAFANA_PASS)" "$(GRAFANA_URL)/api/dashboards/uid/{}" | \
	python3 -c "import sys, json; data = json.load(sys.stdin)['dashboard']; data['id'] = None; print(json.dumps(data, indent=2))" \
	> configs/grafana/dashboards/dashboard.json
	@echo "Успешно! Файл configs/grafana/dashboards/dashboard.json перезаписан."
