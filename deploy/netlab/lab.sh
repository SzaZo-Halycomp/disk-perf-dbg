#!/bin/sh
# Roles of the network lab (SPEC §12, ADR 007). Each device replaces Docker's
# default route with the lab's, so nothing reaches the real internet:
#   fbmon, lanbox 192.168.77.0/24 -> router .1 | 100.64.77.2 -> isp 100.64.77.1
#   | 198.51.100.1 -> "internet" 198.51.100.10 (DNS for example.com, TCP 443)
set -eu
case "$1" in
router)
	ip route replace default via 100.64.77.1
	# the router's DNS forwards to the internet's, like a home router
	dnsmasq --no-resolv --no-hosts --server=198.51.100.10 --listen-address=192.168.77.1 --bind-interfaces
	;;
isp)
	# the rest of the "internet" is behind the internet box (it drops what it does not own)
	ip route replace default via 198.51.100.10
	ip route replace 192.168.77.0/24 via 100.64.77.2
	;;
internet)
	# routes back to the lab only: what it does not own ends here
	while ip route del default 2>/dev/null; do :; done
	ip route replace 192.168.77.0/24 via 198.51.100.1
	ip route replace 100.64.77.0/24 via 198.51.100.1
	/bin/sh /lab.sh dns
	exec socat TCP-LISTEN:443,fork,reuseaddr SYSTEM:true
	;;
dns) # (re)start the internet's DNS server; the dnsdown scenario stops it
	exec dnsmasq --no-resolv --no-hosts --listen-address=198.51.100.10 --bind-interfaces \
		--address=/example.com/198.51.100.10 --address=/cloudflare.com/198.51.100.10
	;;
lanbox)
	ip route replace default via 192.168.77.1
	;;
cut) # the device goes silent: everything it sends is lost (docker pause would not
	# do: the kernel keeps answering pings and forwarding)
	for i in $(ls /sys/class/net | grep -v '^lo$'); do tc qdisc replace dev "$i" root netem loss 100%; done
	exit 0
	;;
mend)
	for i in $(ls /sys/class/net | grep -v '^lo$'); do tc qdisc del dev "$i" root 2>/dev/null || true; done
	exit 0
	;;
*)
	echo "usage: lab.sh router|isp|internet|dns|lanbox|cut|mend" >&2
	exit 2
	;;
esac
exec sleep infinity
