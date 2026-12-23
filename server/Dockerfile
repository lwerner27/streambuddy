FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/streambuddy-server .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget \
    && adduser -D -H -u 10001 streambuddy
COPY --from=builder /out/streambuddy-server /usr/local/bin/streambuddy-server

ENV STREAM_ADDR=":8080" \
    STREAM_UDP_MUX_PORT="50000"

USER streambuddy
EXPOSE 8080/tcp
EXPOSE 50000/udp

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/health >/dev/null || exit 1

ENTRYPOINT ["streambuddy-server"]
