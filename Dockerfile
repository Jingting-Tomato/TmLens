# syntax=docker/dockerfile:1
# 多阶段构建：前端 dist 由 go:embed 打进服务端二进制，顺序不能反。
# 服务端二进制与各平台 Agent 安装包一起进运行时镜像，
# 这样平台里的「下载 Agent」「主机升级 Agent」在容器里也能正常用。
ARG VERSION=1.9.28

FROM node:20-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci --registry=https://registry.npmmirror.com || npm install --registry=https://registry.npmmirror.com
COPY web/ ./
RUN npm run build

FROM golang:1.22-alpine AS go
ARG VERSION
RUN apk add --no-cache zip
ENV GOPROXY=https://goproxy.cn,direct
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/loglens-server ./cmd/loglens-server
RUN set -eux; mkdir -p /out/release; cd /src; \
    for os in linux darwin; do \
      for arch in amd64 arm64; do \
        CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
          -o /out/release/loglens-agent-$os-$arch ./cmd/loglens-agent; \
      done; \
    done; \
    for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath \
        -o /out/release/loglens-agent-windows-$arch.exe ./cmd/loglens-agent; \
      (cd /out/release && zip -q loglens-agent-windows-$arch.zip loglens-agent-windows-$arch.exe); \
    done; \
    echo "${VERSION}" > /out/release/AGENT_VERSION; \
    cd /out/release && sha256sum loglens-agent-* > SHA256SUMS

FROM alpine:3.19
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=go /out/loglens-server /app/loglens-server
COPY --from=go /out/release /app/release
ENV LOGLENS_LISTEN=0.0.0.0:8080 \
    LOGLENS_DATA_DIR=/data/loglens \
    LOGLENS_RELEASE_DIR=/app/release \
    SYSLOG_UDP=0.0.0.0:514 \
    SYSLOG_TCP=0.0.0.0:514
VOLUME ["/data/loglens"]
EXPOSE 8080 8443 514/udp 514/tcp
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/api/meta || exit 1
ENTRYPOINT ["/app/loglens-server"]
