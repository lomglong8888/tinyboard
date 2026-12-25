# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=1.1.1
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/tinyboard .

FROM alpine:3.22
RUN addgroup -S -g 10001 tinyboard \
    && adduser -S -D -H -u 10001 -G tinyboard -s /sbin/nologin tinyboard

WORKDIR /app
COPY --from=build /out/tinyboard /app/tinyboard
RUN mkdir -p /data && chown 10001:10001 /data && chmod 0750 /data

# 容器内必须监听所有网卡，宿主机端口映射才能访问。
ENV BOARD_ADDR=0.0.0.0:8080 \
    BOARD_DB=/data/board.db

USER 10001:10001
EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["/app/tinyboard"]
