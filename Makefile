.DEFAULT_GOAL := help

.PHONY: help deploy-app deploy-monitoring configure-grafana deploy-all export-dashboard down clean host-metrics-up host-metrics-down

SOCKET ?= /var/run/docker.sock
HOST_DIR ?= $(PWD)
CACHE_BUST = $(shell date +%s)

help: ## Показать эту справку
	@echo "Использование: make [команда]\n"
	@echo "Доступные команды:"
	@awk 'BEGIN {FS = ":.*## "}; /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

deploy-app: ## Запуск базы данных MariaDB и Uptime Kuma
	dagger call deploy-app --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

deploy-monitoring: host-metrics-up ## Запуск Prometheus, Grafana и экспортеров
	dagger call deploy-monitoring --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

configure-grafana: ## Настройка Prometheus Data Source и дашборда в Grafana
	dagger call configure-grafana --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

deploy-all: host-metrics-up ## Полный цикл: приложение + мониторинг + Grafana + финальная валидация всех систем
	dagger call deploy-all --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)" 


down: host-metrics-down ## Остановить и удалить все контейнеры (с сохранением данных)
	dagger call down --socket=$(SOCKET) --host-dir="$(HOST_DIR)"

clean: host-metrics-down ## Полная очистка: удалить контейнеры, volumes (сброс БД) и сеть
	dagger call clean --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --confirm=true

host-metrics-up:
	@scripts/host-metrics-up.sh

host-metrics-down:
	@scripts/host-metrics-down.sh 