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

FROM alpine:3.20
RUN addgroup -S app && adduser -S -G app app
COPY --from=build /keeper /usr/local/bin/keeper
USER app
EXPOSE 8080
ENTRYPOINT ["keeper"]
CMD ["serve"]
