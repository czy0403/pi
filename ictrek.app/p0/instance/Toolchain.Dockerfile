# Bootstrap HTTPS for apt before the slim image has its own CA bundle.
FROM node:26-bookworm@sha256:46b1474ea201f33d5e7e48161021d9951de265d886ec0e638ebfb430ac3e84be AS certificates

# User-facing tools only. No Pi checkout or build dependencies from the dev image.
FROM node:26-bookworm-slim@sha256:91800df00693b328158b9ed5ed77eb28d63afdba500fed37789eed57dc17e214
RUN --mount=type=bind,from=certificates,source=/etc/ssl/certs/ca-certificates.crt,target=/tmp/debian-ca.crt \
    sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
 && printf 'Acquire::https::CaInfo "/tmp/debian-ca.crt";\n' > /etc/apt/apt.conf.d/99vi-roam-ca \
 && apt-get -o Acquire::Retries=3 update \
 && apt-get install -y --no-install-recommends \
      bash build-essential ca-certificates curl wget jq git git-lfs gh=2.23.0+dfsg1-1 \
      openssh-client ripgrep fd-find findutils procps python3 python3-pip python3-venv zip unzip tar \
 && ln -s /usr/bin/fdfind /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/* /etc/apt/apt.conf.d/99vi-roam-ca
RUN --mount=type=cache,target=/root/.npm \
    python3 -m pip install --no-cache-dir --break-system-packages --only-binary=:all: --no-deps uv==0.9.5 \
 && npm install -g --ignore-scripts --no-audit --no-fund pnpm@10.20.0
RUN install -d -o node -g node /home/node/work
USER node
WORKDIR /home/node/work
