# syntax=docker/dockerfile:1

FROM node:26-alpine AS web-builder
WORKDIR /src/web
RUN npm install -g pnpm@12
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN --mount=type=cache,id=pnpm-store,target=/pnpm/store \
	pnpm install --frozen-lockfile --store-dir=/pnpm/store
COPY web/ ./
ARG APP_COMMIT=""
ARG APP_VERSION=""
RUN APP_COMMIT="${APP_COMMIT}" APP_VERSION="${APP_VERSION}" pnpm run build

FROM golang:1.27-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
	go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
ARG APP_COMMIT=""
ARG APP_VERSION=""
RUN --mount=type=cache,target=/go/pkg/mod \
	--mount=type=cache,target=/root/.cache/go-build \
	CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X github.com/nathanperkins/splitledger/internal/buildinfo.Commit=${APP_COMMIT} -X github.com/nathanperkins/splitledger/internal/buildinfo.Version=${APP_VERSION}" -o /out/splitledger ./cmd/server

FROM litestream/litestream:0.5.21-scratch AS litestream

FROM alpine:3.25
RUN apk upgrade --no-cache \
	&& apk add --no-cache ca-certificates tzdata \
	&& addgroup -g 10001 -S splitledger \
	&& adduser -u 10001 -S -G splitledger -h /app splitledger

COPY --from=go-builder /out/splitledger /usr/local/bin/splitledger
COPY --from=litestream /usr/local/bin/litestream /usr/local/bin/litestream
COPY --from=web-builder /src/web/dist /app/web/dist
COPY deploy/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod 0755 /usr/local/bin/entrypoint.sh

WORKDIR /app
USER 10001:10001
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
	CMD wget -qO- http://127.0.0.1:8080/api/health >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
