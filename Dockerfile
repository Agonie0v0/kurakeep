# Stage 1: 构建 React + Vite 前端静态资源（vite.config.ts 输出目录为 ../web/dist）
FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend-builder

WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN if [ -f package-lock.json ]; then \
      npm ci --no-audit --no-fund; \
    else \
      npm install --no-audit --no-fund; \
    fi && \
    mv node_modules /tmp/node_modules

COPY frontend/ ./
# 避免宿主机（如 Windows）本地 frontend/node_modules 覆盖容器内依赖
RUN rm -rf node_modules && \
    mv /tmp/node_modules ./node_modules && \
    npm run build

# Stage 2: 编译 Go 后端（内嵌 Stage 1 构建生成的 /src/web/dist）
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS backend-builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=v2.6.1
ARG COMMIT=none
ARG BUILD_TIME=unknown

ENV CGO_ENABLED=0

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/ ./web/
RUN rm -rf ./web/dist
COPY --from=frontend-builder /src/web/dist ./web/dist

RUN MAIN_PKG="./cmd/kurakeep"; \
    if [ ! -d "$MAIN_PKG" ]; then MAIN_PKG="./cmd/..."; fi; \
    GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH}" go build -trimpath \
      -ldflags="-s -w -X 'github.com/Agonie0v0/kurakeep/internal/version.Version=${VERSION}' -X 'github.com/Agonie0v0/kurakeep/internal/version.Commit=${COMMIT}' -X 'github.com/Agonie0v0/kurakeep/internal/version.BuildTime=${BUILD_TIME}'" \
      -o /out/kurakeep "$MAIN_PKG"

# Stage 3: 下载官方静态 7zzs（原生支持 RAR5 / 7z / ZIP / 分卷 / AES-256 加密，零 musl/glibc 依赖）
FROM --platform=$BUILDPLATFORM alpine:3.21 AS sevenzip-builder

ARG TARGETARCH
ARG SEVENZIP_VERSION=24.09

RUN apk add --no-cache curl xz && \
    case "${TARGETARCH}" in \
      amd64) ARCH_SUFFIX="x64" ;; \
      arm64) ARCH_SUFFIX="arm64" ;; \
      *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac && \
    VER_NUM="$(printf '%s' "${SEVENZIP_VERSION}" | tr -d '.')" && \
    URL="https://github.com/ip7z/7zip/releases/download/${SEVENZIP_VERSION}/7z${VER_NUM}-linux-${ARCH_SUFFIX}.tar.xz" && \
    mkdir -p /tmp/7z /out && \
    curl -fsSL "$URL" -o /tmp/7z.tar.xz && \
    xz -dc /tmp/7z.tar.xz | tar -xf - -C /tmp/7z 7zzs && \
    mv /tmp/7z/7zzs /out/7zz && \
    chmod 755 /out/7zz && \
    test -s /out/7zz && \
    rm -rf /tmp/7z /tmp/7z.tar.xz

# Stage 4: 最小化运行时镜像
FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata ffmpeg && \
    mkdir -p /data

COPY --from=backend-builder /out/kurakeep /usr/local/bin/kurakeep
COPY --from=sevenzip-builder /out/7zz /usr/local/bin/7zz

RUN /usr/local/bin/7zz i >/dev/null

ENV KURAKEEP_DATA_DIR=/data \
    KURAKEEP_PORT=8080 \
    TZ=Asia/Shanghai

VOLUME /data
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/kurakeep"]
