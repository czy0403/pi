ARG BASE=vi-roam-tools:0.1.0-p0.13
FROM ${BASE}
USER root
ARG IMAGE_VERSION=0.1.0-p0.14
COPY p0/instance/tools.yaml /opt/vi-tools/
COPY --chmod=755 p0/instance/tools.py /usr/local/bin/tools
RUN tools record \
 && mkdir -p /etc/ssh/ssh_config.d \
 && printf 'Host !localhost !127.0.0.1 !::1 *\n    ProxyCommand /usr/local/bin/node /opt/pi/ssh-proxy.mjs %%h %%p\n' > /etc/ssh/ssh_config.d/vi-roam.conf
USER node
RUN tools verify
COPY plugins/environment /opt/pi/ictrek.app/plugins/environment/
COPY plugins/scheduler /opt/pi/ictrek.app/plugins/scheduler/
COPY plugins/vos-frame /opt/pi/ictrek.app/plugins/vos-frame/
COPY p0/instance/bridge.mjs p0/instance/models.mjs p0/instance/credentials.mjs p0/instance/catalog.mjs p0/instance/network.mjs p0/instance/ssh-proxy.mjs /opt/pi/
ENV HTTPS_PROXY=http://127.0.0.1:43129 https_proxy=http://127.0.0.1:43129 NO_PROXY=localhost,127.0.0.1,::1 no_proxy=localhost,127.0.0.1,::1 NODE_USE_ENV_PROXY=1
ENV HTTP_PROXY=http://127.0.0.1:43129 http_proxy=http://127.0.0.1:43129
CMD ["node","/opt/pi/bridge.mjs"]
