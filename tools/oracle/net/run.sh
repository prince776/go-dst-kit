#!/usr/bin/env bash
# The network oracle: each case of netcase (internal/netoracle/netcase) run
# on simnet and on the real kernel, side by side. The real side is two
# network namespaces per case joined by a bridge: the client in a, the
# server in b. The faults the cases ask for are, on the kernel:
#
#   silence  b's firewall drops everything (a host that lost power, on a
#            routed network: nothing answers, not even ARP's absence)
#   cut      the same, undone by heal (a partition, both ways)
#   stop     SIGSTOP to the server process (its kernel still answers)
#   kill     SIGKILL to the server process
#   reboot   after silence: the server killed and b's kernel made to
#            forget its connections (ss -K) while nothing leaves b, then
#            the firewall opened and the server started again (a host
#            back with no memory of the connection)
#
# All cases run at once; the longest (the retransmission timeout) takes
# about 16 minutes. Kernel timers are as shipped. Run as root with Go on
# PATH. Output: per case, simnet's lines and the kernel's, and whether
# they agree (the same events, each within 1.5s or 3% of the other's
# time: a kernel timer fires up to a step of its timer wheel late, which
# adds up to about a second over a dial's first retransmissions).
#
#   sudo PATH=$PATH tools/oracle/net/run.sh [outdir] [case ...]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-$(mktemp -d)}
shift || true
mkdir -p "$out"
bin="$out/netcase"
(cd "$here/../../.." && go build -o "$bin" ./internal/netoracle/netcase)
mapfile -t all < <("$bin" list | cut -f1)
want=("$@")
[ ${#want[@]} -gt 0 ] || want=("${all[@]}")

ns_b() { # i mode: make b$i and start its server
  local i=$1 mode=$2
  ip netns add "nb$i"
  ip link add "nb$i" type veth peer name eth0 netns "nb$i"
  ip link set "nb$i" master "nbr$i" up
  ip -n "nb$i" link set lo up
  ip -n "nb$i" link set eth0 up
  ip -n "nb$i" addr add "10.78.$i.2/24" dev eth0
  ip netns exec "nb$i" "$bin" server "$mode" 0.0.0.0:7000 &
  echo $! > "$out/server.$i"
}

cleanup() {
  for i in "${!want[@]}"; do
    for f in "$out/server.$i" "$out/client.$i"; do [ -f "$f" ] && kill -9 "$(cat "$f")" 2>/dev/null || true; done
    ip netns del "na$i" 2>/dev/null || true
    ip netns del "nb$i" 2>/dev/null || true
    ip link del "na$i" 2>/dev/null || true
    ip link del "nb$i" 2>/dev/null || true
    ip link del "nbr$i" 2>/dev/null || true
  done
}
trap cleanup EXIT
cleanup

# The actions, called by the client as "$NETCASE_ACT ACTION".
cat > "$out/act.sh" <<ACT
#!/usr/bin/env bash
set -e
i=\$1; a=\$2
case \$a in
  silence|cut) ip netns exec nb\$i iptables -A INPUT -j DROP; ip netns exec nb\$i iptables -A OUTPUT -j DROP ;;
  heal) ip netns exec nb\$i iptables -F ;;
  stop) kill -STOP \$(cat $out/server.\$i) ;;
  cont) kill -CONT \$(cat $out/server.\$i) ;;
  kill) kill -KILL \$(cat $out/server.\$i) ;;
  reboot)
    kill -KILL \$(cat $out/server.\$i) || true
    ip netns exec nb\$i ss -K dst 10.78.\$i.1 > /dev/null
    ip netns exec nb\$i iptables -F
    ip netns exec nb\$i $bin server \$(cat $out/mode.\$i) 0.0.0.0:7000 > /dev/null 2>&1 &
    echo \$! > $out/server.\$i ;;
  *) echo "act: no action \$a" >&2; exit 1 ;;
esac
ACT
chmod +x "$out/act.sh"

echo "kernel	$(uname -r)	HZ $(grep -E '^CONFIG_HZ=' /boot/config-"$(uname -r)" 2>/dev/null | cut -d= -f2)"
for k in tcp_retries2 tcp_syn_retries tcp_keepalive_time; do echo "$k	$(sysctl -n net.ipv4.$k)"; done

for i in "${!want[@]}"; do
  c=${want[$i]}
  mode=$("$bin" list | awk -F'\t' -v c="$c" '$1==c{print $2}')
  echo "$mode" > "$out/mode.$i"
  "$bin" sim "$c" > "$out/$c.sim"
  ip link add "nbr$i" type bridge; ip link set "nbr$i" up
  ip netns add "na$i"
  ip link add "na$i" type veth peer name eth0 netns "na$i"
  ip link set "na$i" master "nbr$i" up
  ip -n "na$i" link set lo up
  ip -n "na$i" link set eth0 up
  ip -n "na$i" addr add "10.78.$i.1/24" dev eth0
  ns_b "$i" "$mode"
done
sleep 1
for i in "${!want[@]}"; do
  c=${want[$i]}
  ip netns exec "na$i" tcpdump -i eth0 -tt -n -l tcp > "$out/$c.pcap.txt" 2>/dev/null &
  echo $! > "$out/dump.$i"
  NETCASE_ACT="$out/act.sh $i" ip netns exec "na$i" "$bin" client "$c" "10.78.$i.2:7000" > "$out/$c.kernel" 2> "$out/$c.err" &
  echo $! > "$out/client.$i"
done
for i in "${!want[@]}"; do wait "$(cat "$out/client.$i")" || true; done
for i in "${!want[@]}"; do kill "$(cat "$out/dump.$i")" 2>/dev/null || true; done

python3 - "$out" "${want[@]}" <<'PY' | tee "$out/result.md"
import sys
out, cases = sys.argv[1], sys.argv[2:]
def lines(path):
    rows = []
    for l in open(path):
        l = l.rstrip("\n")
        t, _, what = l.partition("\t")
        try:
            rows.append((float(t), what))
        except ValueError:
            rows.append((None, l))
    return rows
print("| case | simnet | kernel | agree |")
print("|---|---|---|---|")
for c in cases:
    s, k = lines(f"{out}/{c}.sim"), lines(f"{out}/{c}.kernel")
    same = len(s) == len(k) and all(
        a[1] == b[1] and (a[0] is None) == (b[0] is None) and (a[0] is None or abs(a[0] - b[0]) <= max(1.5, 0.03 * max(a[0], b[0])))
        for a, b in zip(s, k))
    fmt = lambda rows: "<br>".join((f"{t:.1f}s " if t is not None else "") + w for t, w in rows) or "(nothing)"
    print(f"| {c} | {fmt(s)} | {fmt(k)} | {'yes' if same else '**no**'} |")
PY
