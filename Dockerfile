# Multi-stage build: compile a static binary, ship it in a minimal image
# (ADR 0001). The runtime stage runs as a non-root user.

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY migrations/ ./migrations/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /keeper ./cmd/keeper

# The backup tooling (issue 018) shells out to pg_dump/psql, so the
# runtime carries the PostgreSQL 18 client — the same major as the
# stack's postgres:18-alpine server (and the same minor it ships).
# Alpine 3.20 has no PostgreSQL 18 client package; 3.25 does.
FROM alpine:3.25
RUN apk add --no-cache postgresql18-client
RUN addgroup -S app && adduser -S -G app app
COPY --from=build /keeper /usr/local/bin/keeper
# The runtime user is non-root, but the compose stack mounts named volumes
# at /data/blobs and /backups — which Docker creates root-owned when the
# image does not. Pre-create the data directories owned by the runtime user:
# a fresh named volume inherits the image directory's ownership, so blob
# writes and backups work on the first `docker compose up` (issue 45).
RUN mkdir -p /data/blobs /backups && chown -R app:app /data /backups
USER app
EXPOSE 8080
ENTRYPOINT ["keeper"]
CMD ["serve"]
