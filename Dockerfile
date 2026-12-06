# syntax=docker/dockerfile:1
FROM golang:1.24-alpine AS build

WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gateway ./cmd/gateway

FROM alpine:3.22

RUN apk add --no-cache ca-certificates ffmpeg \
    && addgroup -S -g 10001 gateway \
    && adduser -S -D -H -u 10001 -G gateway gateway

COPY --from=build /out/gateway /usr/local/bin/gateway

USER 10001:10001
ENV LISTEN_ADDR=0.0.0.0:8080
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -q -O - "http://127.0.0.1:${LISTEN_ADDR##*:}/healthz" || exit 1

ENTRYPOINT ["/usr/local/bin/gateway"]
