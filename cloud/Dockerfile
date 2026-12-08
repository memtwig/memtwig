# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=cloud-dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/memtwig-cloud ./cmd/memtwig-cloud

FROM alpine:3.21

RUN apk add --no-cache ca-certificates git tzdata \
    && adduser -D -u 10001 memtwig \
    && mkdir -p /data/tenants /data/outbox \
    && chmod 700 /data/outbox \
    && chown -R memtwig:memtwig /data

COPY --from=builder /out/memtwig-cloud /usr/local/bin/memtwig-cloud

USER memtwig
WORKDIR /data
VOLUME ["/data/tenants"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/memtwig-cloud"]
