# Reuse the validated ARM64 fork build without its development launcher or mounts.
ARG BASE=vi-roam-base:41f231fa7bc9
FROM ${BASE}
COPY bridge.mjs /opt/pi/bridge.mjs
CMD ["node","/opt/pi/bridge.mjs"]
