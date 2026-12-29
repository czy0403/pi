ARG BASE=vi-roam-base:41f231fa7bc9
FROM ${BASE}
USER root
RUN sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources && \
    apt-get -o Acquire::Retries=3 update && apt-get install -y --no-install-recommends \
    jq git-lfs gh=2.23.0+dfsg1-1 ripgrep fd-find python3-pip python3-venv zip unzip && \
    ln -s /usr/bin/fdfind /usr/local/bin/fd && rm -rf /var/lib/apt/lists/*
RUN python3 -m pip install --no-cache-dir --break-system-packages --only-binary=:all: --no-deps uv==0.9.5 && \
    npm install -g --ignore-scripts --no-audit --no-fund pnpm@10.20.0
USER node
