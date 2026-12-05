# syntax=docker/dockerfile:1
# Phase 7 run verifier: headless Godot running the client's
# src/server/verify_main.gd. It claims pending single-player runs from Nakama
# (server-to-server RPC with the runtime HTTP key), re-simulates each replay
# and reports the verdict. Development stacks only for now (not deployed).
#
# The client checkout is an additional build context, so the verifier runs
# exactly the simulation code of the client it verifies:
#   docker build --build-context client=../pacman-client \
#     -f deploy/verifier.Dockerfile -t pacman-arena/verifier:dev deploy
# The client commit must have the same SIM_VERSION as the clients whose runs
# it checks; other versions are rejected as "sim_version".
FROM debian:bookworm-slim AS godot
ARG GODOT_VERSION=4.7.2
# SHA-256 of the official Godot_v4.7.2-stable_linux.x86_64.zip release asset.
ARG GODOT_SHA256=cadd3204e728a35d3f13adb7fd0d7902636b79f6b95c40c265eb73b6c35329e4
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl unzip \
    && rm -rf /var/lib/apt/lists/*
# Optional build secret "ca": extra CA bundle for a TLS-intercepting proxy.
RUN --mount=type=secret,id=ca,required=false \
    set -eu; if [ -f /run/secrets/ca ]; then export CURL_CA_BUNDLE=/run/secrets/ca; fi; \
    curl -fsSL -o /tmp/godot.zip \
      "https://github.com/godotengine/godot/releases/download/${GODOT_VERSION}-stable/Godot_v${GODOT_VERSION}-stable_linux.x86_64.zip"; \
    echo "${GODOT_SHA256}  /tmp/godot.zip" | sha256sum -c -; \
    unzip -q /tmp/godot.zip -d /opt/godot; rm /tmp/godot.zip; \
    mv /opt/godot/Godot_v${GODOT_VERSION}-stable_linux.x86_64 /opt/godot/godot

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libfontconfig1 \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --create-home --home-dir /home/verifier verifier
COPY --from=godot /opt/godot/godot /usr/local/bin/godot
COPY --from=client --chown=verifier:verifier src /app/src
COPY --from=client --chown=verifier:verifier assets /app/assets
COPY --from=client --chown=verifier:verifier scenes /app/scenes
COPY --from=client --chown=verifier:verifier addons /app/addons
COPY --from=client --chown=verifier:verifier project.godot icon.svg icon.svg.import /app/
USER verifier
WORKDIR /app
# Builds the class cache (class_name) and imports resources once.
RUN godot --headless --path /app --import 2>&1 | tail -n 3
# ARENA_HTTP_KEY comes from the environment (never the command line).
ENTRYPOINT ["godot", "--headless", "--path", "/app", "-s", "src/server/verify_main.gd", "--"]
CMD ["--nakama-url=http://nakama:7350"]
