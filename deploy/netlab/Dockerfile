# The network lab's devices (SPEC §12, ADR 007): router, isp, internet, lanbox.
FROM alpine:3
RUN apk add --no-cache dnsmasq socat iproute2
COPY deploy/netlab/lab.sh /lab.sh
ENTRYPOINT ["/bin/sh", "/lab.sh"]
