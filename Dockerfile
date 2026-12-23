# Build lightweight web UI (optional — enable with STREAM_WEB_DIR=/srv/web)
FROM node:22-alpine AS web
WORKDIR /web
COPY client/frontend/package.json client/frontend/package-lock.json ./
RUN npm ci
COPY client/frontend/ ./
RUN npm run build

# Build Go SFU server
FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/streambuddy-server .

# Minimal runtime image (~20 MB)
FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget \
    && adduser -D -H -u 10001 streambuddy

COPY --from=builder /out/streambuddy-server /usr/local/bin/streambuddy-server
COPY --from=web /web/dist /srv/web

ENV STREAM_ADDR=":8080" \
    STREAM_UDP_MUX_PORT="50000" \
    STREAM_WEB_DIR=""

USER streambuddy
EXPOSE 8080/tcp
EXPOSE 50000/udp

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/health >/dev/null || exit 1

ENTRYPOINT ["streambuddy-server"]
