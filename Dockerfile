# syntax=docker/dockerfile:1
# Image de livraison de DeployOps (ADR-014) : API, Worker et interface web.
# Versions épinglées ; mettre à jour ensemble et noter le changement dans
# docs/installation/update.md.

# ---------------------------------------------------------------- Interface web
FROM node:22.23.5-alpine3.24 AS web
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml ./
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

# ---------------------------------------------------------------- Binaires Go
FROM golang:1.26.11-alpine3.24 AS go
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY migrations/ migrations/
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags "-s -w" -o /out/deployops-api ./cmd/api && \
    go build -ldflags "-s -w" -o /out/deployops-worker ./cmd/worker

# ---------------------------------------------------------------- Exécution
# Image officielle du client Docker : CLI, buildx, compose, git et ssh aux
# versions de cette étiquette, sur Alpine 3.24 (le Worker pilote Docker et
# clone les dépôts ; l'API n'utilise aucun de ces outils).
FROM docker:29.9.3-cli-alpine3.24
ARG VERSION=dev
LABEL org.opencontainers.image.title="DeployOps" \
      org.opencontainers.image.version="${VERSION}"
# apk upgrade : correctifs de sécurité de la branche Alpine 3.24 publiés
# après l'étiquette de base (analyse Trivy de `make image-scan`).
RUN apk upgrade --no-cache && \
    addgroup -S -g 10001 deployops && \
    adduser -S -D -u 10001 -G deployops -h /home/deployops deployops
COPY --from=go /out/ /usr/local/bin/
COPY --from=web /src/web/dist/ /usr/share/deployops/web/
ENV DEPLOYOPS_WEB_DIR=/usr/share/deployops/web \
    DEPLOYOPS_API_ADDR=0.0.0.0:8080 \
    DEPLOYOPS_LOG_FORMAT=json
ENTRYPOINT []
USER 10001:10001
WORKDIR /home/deployops
EXPOSE 8080
CMD ["deployops-api"]
