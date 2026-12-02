# syntax=docker/dockerfile:1

# 前端：Node 阶段产出 web/dist（镜像内自建，运行镜像不含 Node）
FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# 后端：Go 阶段把 web/dist 拷进 internal/webfs/dist 后静态编译
FROM golang:1.27 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist ./internal/webfs/dist
ARG TARGETOS TARGETARCH TARGETVARIANT
RUN set -eux; \
    goarm=""; \
    if [ "${TARGETARCH}" = "arm" ]; then goarm="${TARGETVARIANT#v}"; fi; \
    CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" GOARM="${goarm}" \
      go build -trimpath -ldflags "-s -w" -o /out/opensync ./cmd/opensync

# 运行：仅二进制与必要系统数据，无 Node、无 Python、无源码
FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata
VOLUME /app/data
WORKDIR /app
COPY --from=builder /out/opensync /app/opensync
ENV TZ=Asia/Shanghai
EXPOSE 8023 8025
CMD ["./opensync"]
