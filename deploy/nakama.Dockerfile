# syntax=docker/dockerfile:1
# Nakama with the "arena" Go plugin. The plugin and the server must be built
# with the same Go toolchain and nakama-common version: 3.42.0 = Go 1.27.3,
# nakama-common v1.49.0 (docs/10-deployment-architecture.md §3).
FROM heroiclabs/nakama-pluginbuilder:3.42.0 AS builder
ENV CGO_ENABLED=1
WORKDIR /backend
COPY nakama/go.mod nakama/go.sum ./
# Optional build secret "ca": an extra CA bundle, for builds behind a
# TLS-intercepting proxy. Unused otherwise.
RUN --mount=type=secret,id=ca,required=false \
    if [ -f /run/secrets/ca ]; then export SSL_CERT_FILE=/run/secrets/ca; fi; \
    go mod download
COPY nakama/ ./
RUN go vet ./... && go build -trimpath -buildmode=plugin -o /arena.so .

FROM heroiclabs/nakama:3.42.0
COPY --from=builder /arena.so /nakama/data/modules/arena.so
COPY config/nakama.yml /nakama/data/nakama.yml
COPY config/remote_config.json /nakama/data/remote_config.json
