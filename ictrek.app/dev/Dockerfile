FROM rust:bookworm@sha256:ee8a3230f0354f37138a93947f3e75893448215e160623e125340aa2da114b1d AS daemon
WORKDIR /src/packages/env
COPY packages/env/package.json ./
COPY packages/env/daemon daemon/
WORKDIR /src/packages/env/daemon
RUN --mount=type=cache,target=/usr/local/cargo/registry cargo build --release --locked -j 2

FROM node:26-bookworm@sha256:46b1474ea201f33d5e7e48161021d9951de265d886ec0e638ebfb430ac3e84be
WORKDIR /opt/pi
COPY package*.json .npmrc tsconfig*.json ./
COPY scripts scripts
COPY packages packages
COPY apps apps
# Roam's checkout checks require the full installation, including devDependencies.
RUN --mount=type=cache,target=/root/.npm npm ci --ignore-scripts --no-audit --no-fund
RUN npm run hydrate:model-data && npm run build:offline && npm run check:runtime-deps
COPY --from=daemon /src/packages/env/daemon/target/release/pi-env packages/env/daemon/target/release/pi-env
COPY ictrek.app/dev/forward.mjs ./
COPY --chmod=755 ictrek.app/dev/roam /usr/local/bin/roam
RUN mkdir -p /home/node/work && chown node:node /home/node/work
USER node
WORKDIR /home/node/work
CMD ["roam","server","--port","43127"]
