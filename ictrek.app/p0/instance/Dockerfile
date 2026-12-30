# Build from the Pi repository root. BASE is the standalone slim toolchain.
ARG BASE=vi-roam-tools:bookworm-slim
FROM rust:bookworm@sha256:ee8a3230f0354f37138a93947f3e75893448215e160623e125340aa2da114b1d AS daemon
WORKDIR /src/packages/env
COPY packages/env/package.json ./
COPY packages/env/daemon daemon/
WORKDIR /src/packages/env/daemon
RUN --mount=type=cache,target=/usr/local/cargo/registry cargo build --release --locked -j 2

FROM node:26-bookworm@sha256:46b1474ea201f33d5e7e48161021d9951de265d886ec0e638ebfb430ac3e84be AS builder
WORKDIR /src
COPY package*.json .npmrc tsconfig*.json ./
COPY scripts scripts
COPY packages packages
COPY apps apps
RUN --mount=type=cache,target=/root/.npm npm ci --ignore-scripts --no-audit --no-fund
RUN npm run hydrate:model-data
COPY ictrek.app/p0/instance/build-runtime.mjs ictrek.app/p0/instance/
RUN --mount=type=cache,target=/root/.npm node ictrek.app/p0/instance/build-runtime.mjs /runtime \
 && find /runtime/install/node_modules -type f \
    \( -name '*.js.map' -o -name '*.mjs.map' -o -name '*.cjs.map' \
       -o -name '*.d.ts.map' -o -name '*.d.mts.map' -o -name '*.d.cts.map' \) -delete
COPY --from=daemon --chmod=755 /src/packages/env/daemon/target/release/pi-env /tmp/pi-env
RUN install -D -m 755 /tmp/pi-env \
    "/runtime/install/node_modules/@earendil-works/pi-env/bin/pi-env-linux-$(node -p process.arch)/pi-env"

FROM ${BASE}
USER root
ARG IMAGE_VERSION
COPY ictrek.app/p0/instance/tools.yaml /opt/vi-tools/
COPY --chmod=755 ictrek.app/p0/instance/tools.py /usr/local/bin/tools
RUN : "${IMAGE_VERSION:?pass --build-arg IMAGE_VERSION=<version>}" \
 && test ! -e /opt/pi && tools record \
 && mkdir -p /etc/ssh/ssh_config.d \
 && printf 'Host !localhost !127.0.0.1 !::1 *\n    ProxyCommand /usr/local/bin/node /opt/pi/ssh-proxy.mjs %%h %%p\n' > /etc/ssh/ssh_config.d/vi-roam.conf
COPY --from=builder /runtime/install/node_modules /opt/pi/node_modules
COPY ictrek.app/plugins/environment /opt/pi/ictrek.app/plugins/environment/
COPY ictrek.app/plugins/scheduler /opt/pi/ictrek.app/plugins/scheduler/
COPY ictrek.app/plugins/vos-frame /opt/pi/ictrek.app/plugins/vos-frame/
COPY ictrek.app/p0/instance/bridge.mjs ictrek.app/p0/instance/models.mjs ictrek.app/p0/instance/credentials.mjs \
     ictrek.app/p0/instance/catalog.mjs ictrek.app/p0/instance/network.mjs ictrek.app/p0/instance/ssh-proxy.mjs /opt/pi/
USER node
RUN --network=none --mount=type=tmpfs,target=/tmp \
    tools verify && HOME=/tmp /opt/pi/node_modules/.bin/pi-roam --version \
 && "/opt/pi/node_modules/@earendil-works/pi-env/bin/pi-env-linux-$(node -p process.arch)/pi-env" paths --json >/dev/null \
 && du -sb /opt/pi
ENV HTTPS_PROXY=http://127.0.0.1:43129 https_proxy=http://127.0.0.1:43129 NO_PROXY=localhost,127.0.0.1,::1 no_proxy=localhost,127.0.0.1,::1 NODE_USE_ENV_PROXY=1
ENV HTTP_PROXY=http://127.0.0.1:43129 http_proxy=http://127.0.0.1:43129
CMD ["node","/opt/pi/bridge.mjs"]
