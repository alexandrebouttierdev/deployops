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
FROM golang:1.27.5-alpine3.25 AS go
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

# ---------------------------------------------------------------- Docker Compose CLI plugin
# Rebuild from source with patched Go stdlib and x/net. The plugin bundled
# in the Docker CLI image is independently versioned and may lag behind.
FROM golang:1.27.5-alpine3.25 AS compose
RUN apk add --no-cache git=2.56.1-r0
ARG COMPOSE_VERSION=v5.8.1
RUN git clone --depth 1 --branch "${COMPOSE_VERSION}" https://github.com/docker/compose.git /src/compose
WORKDIR /src/compose
RUN go mod edit -require=golang.org/x/net@v0.64.0 -require=golang.org/x/crypto@v0.60.0 && go mod tidy && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/docker/compose/v5/internal.Version=${COMPOSE_VERSION}" -o /out/docker-compose ./cmd

# ---------------------------------------------------------------- Docker CLI recompilée avec Go corrigé
# La CLI de l'image amont a été compilée avec une version Go vulnérable.
FROM golang:1.27.5-alpine3.25 AS docker-cli
RUN apk add --no-cache git=2.56.1-r0
WORKDIR /go/src/github.com/docker/cli
ARG DOCKER_CLI_VERSION=v29.9.3
RUN git clone --depth 1 --branch "${DOCKER_CLI_VERSION}" https://github.com/docker/cli.git .
ENV GOFLAGS=-trimpath
RUN CGO_ENABLED=0 GO_STRIP=1 TARGET=/out ./scripts/build/binary && \
    cp -L /out/docker /out/docker-bin && mv /out/docker-bin /out/docker

# ---------------------------------------------------------------- Buildx recompilé avec Go et x/net corrigés
# Commit amont épinglé pour une construction reproductible.
FROM golang:1.27.5-alpine3.25 AS buildx
RUN apk add --no-cache git=2.56.1-r0
ARG BUILDX_COMMIT=e13a41a2dfa36046dacb12cf217b6a8eac36da8f
RUN git clone https://github.com/docker/buildx.git /src/buildx && \
    git -C /src/buildx checkout --detach "${BUILDX_COMMIT}"
WORKDIR /src/buildx
ENV CGO_ENABLED=0 GOFLAGS=-mod=mod
RUN go mod download && \
    go build -trimpath -ldflags "-s -w -X github.com/docker/buildx/version.Version=dev-${BUILDX_COMMIT}" -o /out/docker-buildx ./cmd/buildx

# ---------------------------------------------------------------- Exécution
# Image officielle pour les outils système, git et ssh. Les binaires Go
# Docker CLI, Buildx et Compose sont reconstruits dans les étapes précédentes.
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
COPY --from=docker-cli /out/docker /usr/local/bin/docker
COPY --from=buildx /out/docker-buildx /usr/local/libexec/docker/cli-plugins/docker-buildx
COPY --from=compose /out/docker-compose /usr/local/libexec/docker/cli-plugins/docker-compose
COPY --from=web /src/web/dist/ /usr/share/deployops/web/
ENV DEPLOYOPS_WEB_DIR=/usr/share/deployops/web \
    DEPLOYOPS_API_ADDR=0.0.0.0:8080 \
    DEPLOYOPS_LOG_FORMAT=json
ENTRYPOINT []
USER 10001:10001
WORKDIR /home/deployops
EXPOSE 8080
CMD ["deployops-api"]
