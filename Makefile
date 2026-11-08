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
