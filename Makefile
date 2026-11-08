.PHONY: deploy-app deploy-monitoring configure-grafana deploy-all

SOCKET ?= /var/run/docker.sock
HOST_DIR ?= $(PWD)

deploy-app:
	dagger call deploy-app --socket=$(SOCKET) --host-dir="$(HOST_DIR)"

deploy-monitoring:
	dagger call deploy-monitoring --socket=$(SOCKET) --host-dir="$(HOST_DIR)"

configure-grafana:
	dagger call configure-grafana --socket=$(SOCKET) --host-dir="$(HOST_DIR)"

deploy-all: deploy-app deploy-monitoring configure-grafana
