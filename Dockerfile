# syntax=docker/dockerfile:1

# --- build ---
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# modernc.org/sqlite is pure Go: static binary, no CGO.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/assemblee-watch .

# --- run ---
FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata wget \
 && adduser -D -u 10001 app \
 && mkdir -p /data/opendata \
 && chown -R app:app /data
COPY --from=build /out/assemblee-watch /usr/local/bin/assemblee-watch
USER app
WORKDIR /data
ENV ADDR=:3498 \
    DB_PATH=/data/assemblee.db \
    DATA_DIR=/data/opendata \
    TZ=Europe/Paris
EXPOSE 3498
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:3498/api/status || exit 1
ENTRYPOINT ["assemblee-watch"]
