#!/bin/sh
# Run inside a disposable WarpDeck image with --network none. No WARP identity,
# host mounts, tun device or NET_ADMIN capability needed.
set -eu
[ ! -e /sys/class/net/eth0 ] || { echo 'use --network none' >&2; exit 1; }
test ! -e /var/lib/warpdeck/config.json
test ! -e /run/warpdeck/supervisor.pid
cd /tmp
mkdir -p /run/warpdeck /var/lib/warpdeck /tmp/web
echo "$$" >/run/warpdeck/supervisor.pid
sed 's/"eth0"/"lo"/;s/"::"/"127.0.0.1"/' /etc/warpdeck/default.json >/var/lib/warpdeck/config.json
warpdeck config set socks.max_connections 128
warpdeck config set socks.backlog 128
warpdeck config set socks.buffer_bytes 32768
warpdeck config set socks.timeouts.connect 10
warpdeck config set socks.tcp_keepalive true
warpdeck config set socks.tcp_nodelay true
warpdeck config set socks.allowed_sources '["127.0.0.1/32"]'
if warpdeck config set socks.backlog -1; then exit 1; fi
warpdeck config validate
warpdeck internal prepare /var/lib/warpdeck/config.json /run/warpdeck/active
cfg=/run/warpdeck/active/3proxy.cfg
grep -qx 'maxconn 128' "$cfg"
grep -qx 'backlog 128' "$cfg"
grep -qx 'timeouts 1 5 30 60 180 1800 15 60 10 5' "$cfg"
echo ready >/tmp/web/index.html
/usr/local/lib/warpdeck/busybox httpd -f -p 127.0.0.1:18080 -h /tmp/web &
web=$!
3proxy "$cfg" &
proxy=$!
trap 'kill "$proxy" "$web" 2>/dev/null || true' EXIT
echo "$proxy" >/run/warpdeck/proxy.pid
i=0
until ss -H -lnt 'sport = :1080' | grep -Eq '^LISTEN +[0-9]+ +128 '; do
  i=$((i+1)); [ "$i" -lt 30 ] || exit 1
  sleep 0.1
done
test "$(curl -fsS --noproxy '' --max-time 5 --socks5 127.0.0.1:1080 http://127.0.0.1:18080/)" = ready
warpdeck status --json >status.json
grep -q '"requested_backlog": 128' status.json
grep -q '"ListenOverflows":' status.json
echo 'PASS: validated settings, real SOCKS5 forwarding, queue and status'
