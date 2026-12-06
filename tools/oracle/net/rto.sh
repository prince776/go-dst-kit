#!/usr/bin/env bash
# What the kernel does with a connection whose peer stops answering while
# data is unacknowledged: how long until the socket fails, and with what.
#
# Three ways for a peer to stop answering, each in its own pair of network
# namespaces joined through a bridge, all three at once:
#
#   drop    the peer's firewall drops everything (a blackhole on the path)
#   down    the peer's interface goes down (a host that lost power: the
#           switch port stays up, nothing answers, ARP included)
#   frozen  the peer's process is stopped (the kernel still acknowledges,
#           so this one must NOT fail: it is the control)
#
# Run as root, with Go on PATH (to build rto.go). tcp_retries2 is left as
# shipped unless RETRIES2 is set, and the run then takes as long as the
# kernel does (about 16 minutes at 15).
# Output: one line per case, and the retransmissions tcpdump saw.
#
#   sudo tools/oracle/net/rto.sh [outdir]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-$(mktemp -d)}
mkdir -p "$out"

# The one end of each case, built once (rto.go, in the tools module).
rto="$out/rto"
(cd "$here/../.." && go build -o "$rto" ./oracle/net)
wait_s=${WAIT:-1500}

cases=(drop down frozen)
cleanup() {
  for i in "${!cases[@]}"; do
    ip netns pids "rto-a$i" 2>/dev/null | xargs -r kill -9 2>/dev/null || true
    ip netns pids "rto-b$i" 2>/dev/null | xargs -r kill -9 2>/dev/null || true
    ip netns del "rto-a$i" 2>/dev/null || true
    ip netns del "rto-b$i" 2>/dev/null || true
    ip link del "rto-br$i" 2>/dev/null || true
    ip link del "rto-a$i" 2>/dev/null || true
    ip link del "rto-b$i" 2>/dev/null || true
  done
}
trap cleanup EXIT
cleanup

echo "kernel	$(uname -r)"
echo "tcp_retries2 (shipped)	$(sysctl -n net.ipv4.tcp_retries2)"

for i in "${!cases[@]}"; do
  c=${cases[$i]} a="rto-a$i" b="rto-b$i" br="rto-br$i"
  ip netns add "$a"; ip netns add "$b"
  ip link add "$br" type bridge; ip link set "$br" up
  for side in a b; do
    ns="rto-$side$i"
    ip link add "rto-$side$i" type veth peer name eth0 netns "$ns"
    ip link set "rto-$side$i" master "$br" up
    ip -n "$ns" link set lo up
    ip -n "$ns" link set eth0 up
  done
  ip -n "$a" addr add 10.77.$i.1/24 dev eth0
  ip -n "$b" addr add 10.77.$i.2/24 dev eth0
  # A namespace has its own copy of the sysctl; state what it is.
  if [ -n "${RETRIES2:-}" ]; then
    ip netns exec "$a" sysctl -qw net.ipv4.tcp_retries2="$RETRIES2"
  fi
  echo "$c: tcp_retries2 in the sender's namespace	$(ip netns exec "$a" sysctl -n net.ipv4.tcp_retries2)"

  ip netns exec "$b" "$rto" serve 10.77.$i.2 7000 &
  echo $! > "$out/$c.server"
  sleep 0.5
  ip netns exec "$a" tcpdump -i eth0 -tt -n -l "tcp and src 10.77.$i.1" \
    > "$out/$c.pcap.txt" 2>/dev/null &
  rm -f "$out/$c.ready" "$out/$c.go"
  ip netns exec "$a" "$rto" send 10.77.$i.2 7000 \
    "$out/$c.ready" "$out/$c.go" > "$out/$c.result" &
  echo $! > "$out/$c.client"
done

for i in "${!cases[@]}"; do
  c=${cases[$i]} b="rto-b$i"
  while [ ! -e "$out/$c.ready" ]; do sleep 0.1; done
  case $c in
    drop)   ip netns exec "$b" iptables -A INPUT -j DROP ;;
    down)   ip -n "$b" link set eth0 down ;;
    frozen) kill -STOP "$(cat "$out/$c.server")" ;;
  esac
  touch "$out/$c.go"
done

deadline=$((SECONDS + wait_s))
for c in drop down; do
  while kill -0 "$(cat "$out/$c.client")" 2>/dev/null && [ $SECONDS -lt $deadline ]; do
    sleep 5
  done
done

echo
echo "case	read returned	after (s)	next read	next write	retransmissions"
for c in "${cases[@]}"; do
  # Segments carrying the 13 bytes written into the void: the first is the
  # transmission, the rest are retransmissions.
  n=$(grep -c 'length 13' "$out/$c.pcap.txt" || true)
  if [ -s "$out/$c.result" ]; then
    printf '%s\t%s\t%s\n' "$c" "$(cat "$out/$c.result")" "$((n > 0 ? n - 1 : 0))"
  else
    printf '%s\tstill blocked after %ss\t-\t-\t-\t%s\n' "$c" "$wait_s" "$((n > 0 ? n - 1 : 0))"
  fi
done
echo
for c in drop down; do
  echo "$c: seconds from the write to each retransmission"
  grep 'length 13' "$out/$c.pcap.txt" | awk 'NR==1{t=$1; next}{printf "%.1f ", $1-t} END{print ""}'
done
