# Makefile for wasselni-backend
# Go: prefer 1.25+ toolchain (go.mod requires 1.25); fallback to /usr/local/go
GO_TOOLCHAIN := $(firstword $(wildcard $(HOME)/go/pkg/mod/golang.org/toolchain@*/bin/go))
ifeq ($(GO_TOOLCHAIN),)
GO := /usr/local/go/bin/go
export GOTOOLCHAIN := auto
else
GO := $(GO_TOOLCHAIN)
endif

# Project info
BINARY_NAME := wasselni-api
CMD_DIR := cmd/api
BUILD_DIR := bin

# Environment
ENV_FILE := .env

.PHONY: all run build test deps clean help migrate

# Default target
all: deps build

# Run the server
run: deps
	@if [ ! -f $(ENV_FILE) ]; then \
		echo "Warning: $(ENV_FILE) not found. Creating from .env.example..."; \
		if [ -f .env.example ]; then cp .env.example $(ENV_FILE); else echo "No .env.example found"; fi; \
	fi
	$(GO) run $(CMD_DIR)/main.go

# Build the binary
build:
	@echo "Building $(BINARY_NAME)..."
	@mkdir -p $(BUILD_DIR)
	$(GO) build -o $(BUILD_DIR)/$(BINARY_NAME) $(CMD_DIR)/main.go
	@echo "Built $(BUILD_DIR)/$(BINARY_NAME)"

# Run tests
test:
	$(GO) test -v ./...

# Install dependencies
deps:
	$(GO) mod download
	$(GO) mod tidy

# Clean build artifacts
clean:
	@echo "Cleaning..."
	rm -rf $(BUILD_DIR)
	rm -f $(BINARY_NAME)
	$(GO) clean

# Run database migrations (requires DATABASE_URL env var)
migrate:
	@if [ -z "$(DATABASE_URL)" ]; then \
		echo "Error: DATABASE_URL environment variable not set"; \
		exit 1; \
	fi
	$(GO) run $(CMD_DIR)/main.go --migrate-only

# Populate the DB with admin + 50 riders + 50 drivers + ~200 rides.
# Idempotent — safe to re-run.
seed: deps
	$(GO) run ./cmd/seed

# Spin up postgres + redis + api via docker-compose, run migrations,
# then seed.  Use this as the one-shot "I want a working dev env" target.
pipeline:
	docker compose up -d postgres redis
	@echo "waiting 5s for postgres to be ready..."
	@sleep 5
	$(GO) build -o $(BUILD_DIR)/$(BINARY_NAME) $(CMD_DIR)/main.go
	@echo "running migrations + bootstrapping admin via api binary..."
	@$(BUILD_DIR)/$(BINARY_NAME) & echo $$! > .api.pid; sleep 3; \
		(kill $$(cat .api.pid) 2>/dev/null; rm -f .api.pid) || true
	$(GO) run ./cmd/seed
	@echo ""
	@echo "Pipeline ready ✅"
	@echo "  Admin login: admin@wasselni.dz / Wasselni#2025"
	@echo "  API:         make run"

# Docker targets
docker-build:
	docker build -t wasselni-backend .

docker-run:
	docker-compose up

docker-down:
	docker-compose down

# Development: watch and auto-reload (requires air tool)
dev:
	@command -v air >/dev/null 2>&1 || { echo "Installing air..."; $(GO) install github.com/air-verse/air@latest; }
	air

# Help
help:
	@echo "Available targets:"
	@echo "  all        - Install deps and build"
	@echo "  run        - Run the server (requires .env)"
	@echo "  build      - Build the binary"
	@echo "  test       - Run tests"
	@echo "  deps       - Install dependencies"
	@echo "  clean      - Clean build artifacts"
	@echo "  migrate    - Run database migrations"
	@echo "  dev        - Run with hot reload (requires air)"
	@echo "  docker-build - Build Docker image"
	@echo "  docker-run   - Run with docker-compose"
	@echo "  docker-down  - Stop docker-compose"
