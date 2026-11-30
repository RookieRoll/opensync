# syntax=docker/dockerfile:1

FROM golang:1.27 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
      go build -trimpath -ldflags "-s -w" -o /out/taosync-api ./cmd/taosync-api

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/taosync-api /app/taosync-api
# 静态信任页与下载源清单已由 go:embed 打进二进制
RUN mkdir -p /app/data
VOLUME ["/app/data"]
EXPOSE 8030
CMD ["./taosync-api"]
