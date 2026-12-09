# DeployOps — commandes de développement. `make help` liste les cibles.

# Charge .env s'il existe (format KEY=VALUE, sans guillemets).
-include .env
export

SHELL := /bin/bash
.DEFAULT_GOAL := help

GO          ?= go
PNPM        ?= pnpm
DOCKER      ?= docker
BIN_DIR     := bin
WEB_DIR     := web

GOOSE_VERSION := v3.30.2
SQLC_IMAGE    := sqlc/sqlc:1.31.1
REDOCLY_VERSION := 2.78.0
# goose limité au pilote PostgreSQL.
GOOSE_TAGS := no_clickhouse,no_libsql,no_mssql,no_mysql,no_sqlite3,no_vertica,no_ydb
GOOSE      := $(GO) run -tags $(GOOSE_TAGS) github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir migrations
SQLC       := $(DOCKER) run --rm -u "$$(id -u):$$(id -g)" -v "$(CURDIR):/src:z" -w /src $(SQLC_IMAGE)

GO_BUILD_FLAGS := -trimpath -ldflags "-s -w"

.PHONY: help
help: ## Affiche cette aide
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

## ---------------------------------------------------------------- Environnement

.PHONY: env
env: ## Crée .env depuis .env.example avec une clé de chiffrement générée
	@test ! -e .env || { echo ".env existe déjà : rien n'est modifié" >&2; exit 1; }
	@key="$$($(GO) run ./cmd/api generate-encryption-key)" && \
		sed "s|^DEPLOYOPS_ENCRYPTION_KEY=.*|DEPLOYOPS_ENCRYPTION_KEY=$$key|" .env.example > .env && \
		chmod 600 .env && echo ".env créé (clé de chiffrement générée, permissions 600)"

## ---------------------------------------------------------------- Services

.PHONY: dev-up dev-down dev-reset dev-logs
dev-up: ## Démarre PostgreSQL et Redis (compose.yaml)
	$(DOCKER) compose up -d --wait

dev-down: ## Arrête PostgreSQL et Redis (données conservées)
	$(DOCKER) compose down

dev-reset: ## Arrête les services et SUPPRIME leurs volumes
	$(DOCKER) compose down --volumes

dev-logs: ## Suit les logs des services
	$(DOCKER) compose logs -f

## ---------------------------------------------------------------- Build (ADR-008)

.PHONY: builder
builder: ## Crée le démon BuildKit rootless non privilégié et le builder buildx « deployops »
	./scripts/dev/builder.sh

.PHONY: traefik
traefik: ## Lance Traefik (configuration générée dans var/traefik, ports 8880/8443 sur 127.0.0.1)
	./scripts/dev/traefik.sh

## ---------------------------------------------------------------- Base de données

.PHONY: migrate-up migrate-down migrate-status migrate-create sqlc sqlc-check
migrate-up: require-db ## Applique les migrations
	$(GOOSE) postgres "$$DEPLOYOPS_DATABASE_URL" up

migrate-down: require-db ## Annule la dernière migration
	$(GOOSE) postgres "$$DEPLOYOPS_DATABASE_URL" down

migrate-status: require-db ## Affiche l'état des migrations
	$(GOOSE) postgres "$$DEPLOYOPS_DATABASE_URL" status

migrate-create: ## Crée une migration SQL : make migrate-create name=add_xxx
	@test -n "$(name)" || { echo "usage : make migrate-create name=add_xxx" >&2; exit 1; }
	$(GOOSE) -s create $(name) sql

sqlc: ## Régénère le code d'accès aux données (sqlc)
	$(SQLC) generate

sqlc-check: ## Vérifie que le code sqlc est à jour
	$(SQLC) diff

.PHONY: require-db
require-db:
	@test -n "$$DEPLOYOPS_DATABASE_URL" || { echo "DEPLOYOPS_DATABASE_URL n'est pas défini (copiez .env.example vers .env)" >&2; exit 1; }

## ---------------------------------------------------------------- Backend

.PHONY: fmt fmt-check vet test test-integration test-docker test-e2e test-acme build run-api run-worker
fmt: ## Formate le code Go
	gofmt -w cmd internal migrations

fmt-check: ## Vérifie le formatage Go
	@out="$$(gofmt -l cmd internal migrations)"; if [ -n "$$out" ]; then echo "Fichiers non formatés :"; echo "$$out"; exit 1; fi

vet: ## Analyse statique go vet (unitaire et intégration)
	$(GO) vet ./...
	$(GO) vet -tags integration ./...
	$(GO) vet -tags docker,e2e,acme ./...

test: ## Tests unitaires Go
	$(GO) test -race -count=1 ./...

test-integration: ## Tests d'intégration Go (PostgreSQL et Redis requis)
	@test -n "$$DEPLOYOPS_TEST_DATABASE_URL" || { echo "DEPLOYOPS_TEST_DATABASE_URL n'est pas défini" >&2; exit 1; }
	$(GO) test -race -count=1 -tags integration ./...

test-docker: ## Tests Docker : client, builder, Traefik et scanners (démon Docker et `make builder` requis)
	$(GO) test -count=1 -tags docker ./internal/infrastructure/docker/ ./internal/infrastructure/traefik/ ./internal/infrastructure/scanner/

test-e2e: ## Pipeline de bout en bout : PostgreSQL, Docker et builder requis
	@test -n "$$DEPLOYOPS_TEST_DATABASE_URL" || { echo "DEPLOYOPS_TEST_DATABASE_URL n'est pas défini" >&2; exit 1; }
	$(GO) test -count=1 -tags e2e ./internal/e2e/

PEBBLE_VERSION := v2.10.3
PEBBLE_BIN     := $(CURDIR)/var/bin
test-acme: ## Certificats ACME contre Pebble (autorité de test de Let's Encrypt, compilée localement)
	GOBIN=$(PEBBLE_BIN) $(GO) install github.com/letsencrypt/pebble/v2/cmd/pebble@$(PEBBLE_VERSION) github.com/letsencrypt/pebble/v2/cmd/pebble-challtestsrv@$(PEBBLE_VERSION)
	$(GO) mod download github.com/letsencrypt/pebble/v2@$(PEBBLE_VERSION)
	PATH="$(PEBBLE_BIN):$$PATH" DEPLOYOPS_PEBBLE_DIR="$$($(GO) env GOMODCACHE)/github.com/letsencrypt/pebble/v2@$(PEBBLE_VERSION)" \
		$(GO) test -count=1 -tags acme ./internal/infrastructure/acme/

build: ## Compile bin/deployops-api et bin/deployops-worker
	CGO_ENABLED=0 $(GO) build $(GO_BUILD_FLAGS) -o $(BIN_DIR)/deployops-api ./cmd/api
	CGO_ENABLED=0 $(GO) build $(GO_BUILD_FLAGS) -o $(BIN_DIR)/deployops-worker ./cmd/worker

run-api: ## Lance l'API en local
	$(GO) run ./cmd/api

run-worker: ## Lance le Worker en local
	$(GO) run ./cmd/worker

.PHONY: create-admin
create-admin: require-db ## Crée l'administrateur initial : make create-admin email=admin@example.com
	@test -n "$(email)" || { echo "usage : make create-admin email=admin@example.com" >&2; exit 1; }
	$(GO) run ./cmd/api create-admin --email "$(email)"

## ---------------------------------------------------------------- Frontend

.PHONY: web-install web-dev web-lint web-typecheck web-test web-build test-browser
web-install: ## Installe les dépendances frontend (lockfile figé)
	cd $(WEB_DIR) && $(PNPM) install --frozen-lockfile

web-dev: ## Lance le serveur de développement Vite
	cd $(WEB_DIR) && $(PNPM) dev

web-lint: ## ESLint
	cd $(WEB_DIR) && $(PNPM) lint

web-typecheck: ## Vérification TypeScript
	cd $(WEB_DIR) && $(PNPM) typecheck

web-test: ## Tests Vitest
	cd $(WEB_DIR) && $(PNPM) test

web-build: ## Build de production du frontend
	cd $(WEB_DIR) && $(PNPM) build

test-browser: ## Tests navigateur des parcours critiques (Playwright ; vide la base de test, Redis requis)
	@test -n "$$DEPLOYOPS_TEST_DATABASE_URL" || { echo "DEPLOYOPS_TEST_DATABASE_URL n'est pas défini" >&2; exit 1; }
	cd $(WEB_DIR) && $(PNPM) exec playwright test

## ---------------------------------------------------------------- Livraison (ADR-014)

VERSION       ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
IMAGE         ?= deployops:local
# Image passée à install.sh par test-installer (vide : il la construit).
INSTALLER_IMAGE ?=
HADOLINT_IMAGE := hadolint/hadolint:v2.15.1
TRIVY_IMAGE    := aquasec/trivy:0.76.2
SHELLCHECK_IMAGE := koalaman/shellcheck:v0.11.0

.PHONY: image image-lint image-scan test-install-exposure test-install test-native test-installer
image: ## Construit l'image de livraison (API, Worker, interface web)
	$(DOCKER) build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

image-lint: ## hadolint (Dockerfile), shellcheck (scripts d'installation et de test), validation du Compose
	$(DOCKER) run --rm -i $(HADOLINT_IMAGE) < Dockerfile
	$(DOCKER) run --rm -v "$(CURDIR):/mnt:ro" $(SHELLCHECK_IMAGE) /mnt/deploy/backup.sh /mnt/deploy/compose/setup.sh /mnt/scripts/test/compose-install.sh /mnt/scripts/test/native-install.sh /mnt/scripts/test/browser-e2e-server.sh /mnt/install.sh /mnt/uninstall.sh /mnt/scripts/test/installer.sh /mnt/scripts/test/install-exposure.sh /mnt/scripts/test/install-mode.sh
	mkdir -p var/compose-lint && cp deploy/compose/* var/compose-lint/ && cp deploy/compose/env.example var/compose-lint/.env
	POSTGRES_PASSWORD=lint DEPLOYOPS_REDIS_PASSWORD=lint DOCKER_GID=0 $(DOCKER) compose --project-directory var/compose-lint config -q
	POSTGRES_PASSWORD=lint DEPLOYOPS_REDIS_PASSWORD=lint DOCKER_GID=0 LAN_BIND_ADDR=192.168.1.28 COMPOSE_FILE=$(CURDIR)/var/compose-lint/compose.yaml:$(CURDIR)/var/compose-lint/compose.lan.yaml $(DOCKER) compose --project-directory var/compose-lint config -q
	POSTGRES_PASSWORD=lint DEPLOYOPS_REDIS_PASSWORD=lint DOCKER_GID=0 COMPOSE_PROFILES=tunnel $(DOCKER) compose --project-directory var/compose-lint config -q

image-scan: ## Trivy : vulnérabilités HIGH/CRITICAL corrigeables de l'image (exceptions justifiées : .trivyignore)
	$(DOCKER) run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "$(CURDIR)/.trivyignore:/.trivyignore:ro" $(TRIVY_IMAGE) image \
		--scanners vuln --severity HIGH,CRITICAL --ignore-unfixed --ignorefile /.trivyignore --exit-code 1 --no-progress $(IMAGE)

test-install-exposure: ## Modes d'exposition de install.sh (lan, direct, cloudflare-tunnel), sans root ni démon Docker
	./scripts/test/install-exposure.sh

test-install: ## Installation Docker Compose de bout en bout avec $(IMAGE) (sauvegarde, restauration et mise à jour comprises)
	DEPLOYOPS_IMAGE=$(IMAGE) ./scripts/test/compose-install.sh

test-native: ## Installation native systemd de bout en bout (MACHINE JETABLE : root, paquets, /etc, ports 80/443)
	sudo DEPLOYOPS_NATIVE_TEST=1 DEPLOYOPS_IMAGE=$(IMAGE) ./scripts/test/native-install.sh

test-installer: ## Scripts install.sh et uninstall.sh de bout en bout, mode=compose|native (MACHINE JETABLE : installe DeployOps pour de bon)
	sudo DEPLOYOPS_INSTALLER_TEST=1 DEPLOYOPS_IMAGE=$(INSTALLER_IMAGE) ./scripts/test/installer.sh $(mode)

## ---------------------------------------------------------------- Contrat API

.PHONY: openapi-lint
openapi-lint: ## Valide api/openapi.yaml (Redocly, règles recommandées)
	npx --yes @redocly/cli@$(REDOCLY_VERSION) lint --format=stylish api/openapi.yaml

## ---------------------------------------------------------------- Sécurité du dépôt

GOVULNCHECK_VERSION := v1.9.0
GITLEAKS_IMAGE      := zricethezav/gitleaks:v8.30.1
# osv-scanner : dépendances Go et npm contre la base OSV. Index
# multi-architecture de la v2.7.1, épinglé par digest. L'image embarque Go :
# l'analyse d'appels Go (active par défaut) ne fait échouer que les
# vulnérabilités atteignables, comme govulncheck. Réseau requis (api.osv.dev,
# proxy Go).
OSV_SCANNER_IMAGE   := ghcr.io/google/osv-scanner:v2.7.1@sha256:a70ffffc2bfd33482953e5d6b64c6fcdb30239717a07b0f0d3ab2859ce3e4cde

.PHONY: security-scan
security-scan: ## govulncheck (code atteignable), Gitleaks (tout l'historique), pnpm audit, osv-scanner (base OSV)
	$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...
	$(DOCKER) run --rm --network none -v "$(CURDIR):/repo:ro" $(GITLEAKS_IMAGE) git /repo --redact=100 --no-banner --exit-code 1
	cd $(WEB_DIR) && $(PNPM) audit
	$(DOCKER) run --rm -v "$(CURDIR):/repo:ro" $(OSV_SCANNER_IMAGE) scan source \
		--lockfile /repo/go.mod --lockfile /repo/$(WEB_DIR)/pnpm-lock.yaml

## ---------------------------------------------------------------- Global

.PHONY: check clean
check: fmt-check vet test sqlc-check build openapi-lint web-lint web-typecheck web-test web-build ## Vérifications exécutées par la CI (hors intégration)

clean: ## Supprime les artefacts de build
	rm -rf $(BIN_DIR) $(WEB_DIR)/dist
