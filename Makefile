.PHONY: deploy-app deploy-monitoring configure-grafana deploy-all export-dashboard

SOCKET ?= /var/run/docker.sock
HOST_DIR ?= $(PWD)
CACHE_BUST = $(shell date +%s%N)
GRAFANA_URL ?= http://localhost:3000
GRAFANA_USER ?= admin
GRAFANA_PASS ?= admin

deploy-app:
	dagger call deploy-app --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

deploy-monitoring:
	dagger call deploy-monitoring --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

configure-grafana:
	dagger call configure-grafana --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

deploy-all:
	dagger call deploy-all --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

export-dashboard:
	@echo "Выгрузка актуального дашборда из Grafana..."
	@TMP_FILE=$$(mktemp) && \
	curl -s -u "$(GRAFANA_USER):$(GRAFANA_PASS)" "$(GRAFANA_URL)/api/search?type=dash-db" | \
	python3 -c "import sys, json; items = json.load(sys.stdin); print(items[0]['uid'] if items else sys.exit(1))" | \
	xargs -I {} curl -s -f -u "$(GRAFANA_USER):$(GRAFANA_PASS)" "$(GRAFANA_URL)/api/dashboards/uid/{}" | \
	python3 -c "import sys, json; data = json.load(sys.stdin)['dashboard']; data['id'] = None; print(json.dumps(data, indent=2))" \
	> "$$TMP_FILE" && \
	mv "$$TMP_FILE" configs/grafana/dashboards/dashboard.json && \
	echo "Успешно! Дашборд зафиксирован." || \
	(rm -f "$$TMP_FILE"; echo "Ошибка: не удалось выгрузить дашборд. Оригинальный файл сохранён.")
