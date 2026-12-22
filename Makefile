.PHONY: build build-shim build-fast test install install-ui install-all clean tidy

BIN_DIR := bin
SHIM_DIR := internal/transport/shims
QS_DIR := $(HOME)/.config/quickshell/hyprflow

tidy:
	go mod tidy

build-shim:
	@mkdir -p $(SHIM_DIR) $(BIN_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o $(SHIM_DIR)/flow-shim-linux-amd64 ./cmd/flow-shim
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o $(SHIM_DIR)/flow-shim-linux-arm64 ./cmd/flow-shim
	cp $(SHIM_DIR)/flow-shim-linux-amd64 $(BIN_DIR)/flow-shim

build: build-shim
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -ldflags="-s -w" -o $(BIN_DIR)/flow ./cmd/flow

build-fast:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -o $(BIN_DIR)/flow ./cmd/flow
	CGO_ENABLED=0 go build -o $(BIN_DIR)/flow-shim ./cmd/flow-shim

test:
	go test -v ./...

install: build
	install -Dm755 $(BIN_DIR)/flow $(HOME)/.local/bin/flow
	install -Dm755 $(BIN_DIR)/flow-shim $(HOME)/.local/bin/flow-shim

install-ui:
	@mkdir -p $(QS_DIR)
	cp -f ui/quickshell/*.qml ui/quickshell/*.js $(QS_DIR)/

install-all: install install-ui

clean:
	rm -rf $(BIN_DIR) $(SHIM_DIR)/flow-shim-*
