FROM scratch
COPY gateway /gateway
COPY mdns /mdns
COPY egress /egress
COPY provisioner /provisioner
COPY fonts/niphra-sans.txt /licenses/niphra-sans.txt
COPY --chown=1000:1000 run/ /bridge/run/
USER 1000:1000
ENTRYPOINT ["/gateway"]
