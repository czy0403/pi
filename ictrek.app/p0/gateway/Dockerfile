FROM scratch
COPY gateway /gateway
COPY --chown=1000:1000 run/ /bridge/run/
USER 1000:1000
ENTRYPOINT ["/gateway"]
