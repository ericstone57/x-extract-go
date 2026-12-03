.PHONY: help build build-dashboard sign deploy dev kill test lint fmt clean deps tools tools-update tools-status

SERVER_BINARY=x-extract-server
CLI_BINARY=x-extract-cli
# Install binaries under ~/.local/bin (XDG-standard, always on local disk).
# Avoid ~/bin — a common iCloud Drive symlink target; launchd cannot exec
# dataless iCloud placeholders after reboot and fails silently with EX_CONFIG.
BIN_DIR=$(HOME)/.local/bin
# Code-signing identity for local builds (scripts/create-signing-cert.sh).
# macOS keeps privacy answers, such as access to ~/Downloads, per signing
# identity; unsigned rebuilds would be asked again every time.
SIGN_IDENTITY ?= x-extract local signing

DASH_DIR=web-dashboard
DASH_BUILD=$(DASH_DIR)/build
DASH_SOURCES=$(shell find $(DASH_DIR)/src -type f 2>/dev/null) \
             $(DASH_DIR)/package.json $(DASH_DIR)/bun.lock \
             $(DASH_DIR)/next.config.ts $(DASH_DIR)/tailwind.config.ts

help: ## Display this help screen
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

$(DASH_BUILD): $(DASH_SOURCES)
	cd $(DASH_DIR) && bun run build
	@touch $(DASH_BUILD)

build-dashboard: $(DASH_BUILD) ## Build Next.js dashboard (incremental)

build: build-dashboard ## Build Go binaries into ./bin (rebuilds dashboard if sources changed), signed if SIGN_IDENTITY exists
	go build -o bin/$(SERVER_BINARY) ./cmd/server
	go build -o bin/$(CLI_BINARY) ./cmd/cli
	@$(MAKE) --no-print-directory sign

sign: ## Sign ./bin binaries with SIGN_IDENTITY (skipped when it is not in the keychain)
	@if [ "$$(uname)" = Darwin ] && security find-identity -p codesigning 2>/dev/null | grep -q '"$(SIGN_IDENTITY)"'; then \
		codesign -f -s "$(SIGN_IDENTITY)" --identifier com.x-extract.server bin/$(SERVER_BINARY) 2>/dev/null && \
		codesign -f -s "$(SIGN_IDENTITY)" --identifier com.x-extract.cli bin/$(CLI_BINARY) 2>/dev/null && \
		echo "✓ Signed with \"$(SIGN_IDENTITY)\""; \
	elif [ "$$(uname)" = Darwin ]; then \
		echo "Not signed: no \"$(SIGN_IDENTITY)\" identity (scripts/create-signing-cert.sh creates one)"; \
	fi

# Copy under a temporary name, then rename: a running binary is replaced
# rather than overwritten in place (macOS can kill a process whose signed
# file changes under it).
deploy: build ## Build and copy binaries to $(BIN_DIR) (default ~/.local/bin)
	@mkdir -p $(BIN_DIR)
	cp -f bin/$(SERVER_BINARY) $(BIN_DIR)/.$(SERVER_BINARY).new
	mv -f $(BIN_DIR)/.$(SERVER_BINARY).new $(BIN_DIR)/$(SERVER_BINARY)
	cp -f bin/$(CLI_BINARY) $(BIN_DIR)/.$(CLI_BINARY).new
	mv -f $(BIN_DIR)/.$(CLI_BINARY).new $(BIN_DIR)/$(CLI_BINARY)

kill: ## Stop the running server
	@pkill -9 -f $(SERVER_BINARY) || true

install-service: deploy ## Install x-extract-server as a macOS LaunchAgent (auto-starts on login)
	@./scripts/install-service.sh

uninstall-service: ## Remove the macOS LaunchAgent
	@./scripts/install-service.sh --uninstall

restart-service: ## Restart the server (via launchd if installed, else start directly in background)
	@if launchctl print "gui/$$(id -u)/com.x-extract.server" >/dev/null 2>&1; then \
		launchctl kickstart -k "gui/$$(id -u)/com.x-extract.server"; \
		echo "✓ Restarted via launchd"; \
	else \
		pkill -9 -f $(SERVER_BINARY) || true; \
		$(BIN_DIR)/$(SERVER_BINARY) & \
		echo "✓ Started directly (no LaunchAgent installed)"; \
	fi

dev: deploy restart-service ## Rebuild, deploy to ~/.local/bin, and restart the server

# Download tools: x-extract runs its own yt-dlp, tdl, gallery-dl (with its
# own Python) and ffmpeg/ffprobe from ~/.config/x-extract-go/bin (or
# download.bin_dir), never copies found on PATH. Versions follow the
# *_version settings in the config. TOOL=<name> limits a target to one tool.
tools: ## Install missing download tools (yt-dlp, tdl, gallery-dl, ffmpeg); TOOL=<name> for one
	go run ./cmd/cli tools install $(TOOL)

tools-update: ## Upgrade download tools to the configured versions (default: latest); TOOL=<name> for one
	go run ./cmd/cli tools update $(TOOL)

tools-status: ## Show the installed download tools and their versions
	@go run ./cmd/cli tools status

test: ## Run tests with coverage
	go test -v -race -coverprofile=coverage.txt -covermode=atomic ./...

lint: ## Run go vet and check formatting
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "Code not formatted. Run 'make fmt'" && exit 1)

fmt: ## Format code
	gofmt -w .

clean: ## Clean build artifacts
	rm -rf bin/ dist/
	rm -f coverage.txt coverage.html *.log *.db

deps: ## Download and tidy Go dependencies
	go mod download
	go mod tidy

.DEFAULT_GOAL := help
