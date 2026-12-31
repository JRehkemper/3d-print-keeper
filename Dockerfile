# Multi-stage build: compile a static binary, ship it in a minimal image
# (ADR 0001). The runtime is FROM scratch (issue 51): no base OS, no
# shell, no package manager — the smallest possible attack surface. The
# only dynamic files are the PostgreSQL 18 client tools (issue 018's
# backup/restore) and their link closure, copied from the same image
# tag the stack's database runs, so pg_dump/psql can never drift from
# the server.

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY migrations/ ./migrations/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /keeper ./cmd/keeper
# Pre-create the data directories owned by the runtime user (issue 45):
# a fresh named volume inherits the image directory's ownership, so blob
# writes and backups work on the first `docker compose up`.
RUN mkdir -p /data/blobs /backups && chown -R 100:101 /data /backups

# The PostgreSQL 18 client source (issue 018): the very image the
# stack's database runs — client and server share one tag.
FROM postgres:18-alpine AS pgclient

# FROM scratch (issue 51): keeper is static (CGO_ENABLED=0). The only
# dynamic files are pg_dump/psql and the libraries they link — the
# closure of `ldd pg_dump psql` in the pgclient image: musl's
# loader/libc, libpq, and the crypto/compression/auth libraries. COPY
# fails loudly if the postgres image ever drops or renames one of
# these — bump the tag and re-check the closure.
FROM scratch
COPY --from=build /keeper /usr/local/bin/keeper
COPY --from=pgclient /lib/ld-musl-x86_64.so.1 /lib/ld-musl-x86_64.so.1
COPY --from=pgclient /usr/local/bin/pg_dump /usr/local/bin/pg_dump
COPY --from=pgclient /usr/local/bin/psql /usr/local/bin/psql
COPY --from=pgclient /usr/local/lib/libpq.so.5 /usr/local/lib/libpq.so.5
COPY --from=pgclient /usr/lib/libssl.so.3 /usr/lib/libssl.so.3
COPY --from=pgclient /usr/lib/libcrypto.so.3 /usr/lib/libcrypto.so.3
COPY --from=pgclient /usr/lib/libz.so.1 /usr/lib/libz.so.1
COPY --from=pgclient /usr/lib/libzstd.so.1 /usr/lib/libzstd.so.1
COPY --from=pgclient /usr/lib/liblz4.so.1 /usr/lib/liblz4.so.1
COPY --from=pgclient /usr/lib/libedit.so.0 /usr/lib/libedit.so.0
COPY --from=pgclient /usr/lib/libncursesw.so.6 /usr/lib/libncursesw.so.6
COPY --from=pgclient /usr/lib/libgssapi_krb5.so.2 /usr/lib/libgssapi_krb5.so.2
COPY --from=pgclient /usr/lib/libk5crypto.so.3 /usr/lib/libk5crypto.so.3
COPY --from=pgclient /usr/lib/libkeyutils.so.1 /usr/lib/libkeyutils.so.1
COPY --from=pgclient /usr/lib/libkrb5.so.3 /usr/lib/libkrb5.so.3
COPY --from=pgclient /usr/lib/libkrb5support.so.0 /usr/lib/libkrb5support.so.0
COPY --from=pgclient /usr/lib/liblber.so.2 /usr/lib/liblber.so.2
COPY --from=pgclient /usr/lib/libldap.so.2 /usr/lib/libldap.so.2
COPY --from=pgclient /usr/lib/libsasl2.so.3 /usr/lib/libsasl2.so.3
COPY --from=pgclient /usr/lib/libcom_err.so.2 /usr/lib/libcom_err.so.2
# The data directories, owned by the runtime user (issue 45). --chown
# because COPY --from resets the top-level directories it creates to
# root; the volume that mounts them must inherit the runtime user.
COPY --from=build --chown=100:101 /data /data
COPY --from=build --chown=100:101 /backups /backups
# Numeric user: scratch has no /etc/passwd to resolve names against.
USER 100:101
ENV PATH=/usr/local/bin
EXPOSE 8080
ENTRYPOINT ["keeper"]
CMD ["serve"]
