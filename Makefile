.DEFAULT_GOAL := help

.PHONY: help deploy-app deploy-monitoring configure-grafana deploy-all export-dashboard down clean

SOCKET ?= /var/run/docker.sock
HOST_DIR ?= $(PWD)
CACHE_BUST = $(shell date +%s)

help: ## Показать эту справку
	@echo "Использование: make [команда]\n"
	@echo "Доступные команды:"
	@awk 'BEGIN {FS = ":.*## "}; /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

deploy-app: ## Запуск базы данных MariaDB и Uptime Kuma
	dagger call deploy-app --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

deploy-monitoring: ## Запуск Prometheus, Grafana и экспортеров
	dagger call deploy-monitoring --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

configure-grafana: ## Настройка Prometheus Data Source и дашборда в Grafana
	dagger call configure-grafana --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)"

#deploy-all: deploy-app deploy-monitoring configure-grafana ## Полный цикл развертывания всего стека
deploy-all: 
	dagger call deploy-all --socket=$(SOCKET) --host-dir="$(HOST_DIR)" --cache-bust="$(CACHE_BUST)" 

bootstrap-gallera:
	dagger call bootstrap-galera  --socket=$(SOCKET)  --host-dir="$(HOST_DIR)"  --cache-bust="$(CACHE_BUST)"

down: ## Остановить и удалить все контейнеры (с сохранением данных)
	@echo "Остановка стека мониторинга..."
	@docker compose -f docker-compose.monitoring.yml down
	@echo "Остановка слоя приложения..."
	@docker compose -f docker-compose.app.yml down
	@echo "Все контейнеры остановлены."

clean: ## Полная очистка: удалить контейнеры, volumes (сброс БД) и сеть
	@echo "Остановка и удаление контейнеров с volumes..."
	@docker compose -f docker-compose.monitoring.yml down -v --remove-orphans
	@docker compose -f docker-compose.app.yml down -v --remove-orphans
	@docker network rm monitoring-net 2>/dev/null || true
	@echo "Инфраструктура полностью очищена."

