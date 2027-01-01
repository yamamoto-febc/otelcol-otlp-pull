#!/usr/bin/env bash
# Run from otelcol-otlp-pull after OCB build, on a disposable Linux host.
set -euo pipefail
cd "$(dirname "$0")/.."
test "$(uname -s)" = Linux
test -x build/otlp-pull-collector
lab=$(mktemp -d)
trap 'rm -rf -- "$lab"' EXIT
chmod 755 "$lab"
cp build/otlp-pull-collector "$lab/collector"
cp -R examples "$lab/examples"
mkdir "$lab/integration"
chmod 755 "$lab/integration"
go test -c -tags=isolation -o "$lab/integration/check" ./integration
# The test and Source have different unprivileged UIDs. A Source-owned
# launcher accepts only the config path, runs the fixed Collector and
# forwards its output. No test process can switch UID or retain capabilities.
mkfifo "$lab/request" "$lab/output"
chmod 600 "$lab/request" "$lab/output"
cat > "$lab/source" <<'WRAPPER'
#!/usr/bin/env bash
set -euo pipefail
lab=$(dirname "$0")
test "$1" = --config
timeout 5s bash -c 'printf "%s\n" "$@" > "$0/request"' "$lab" \
  "$2" "$SOURCE" "$INGRESS" "$SOURCE_METRICS_PORT"
stop_source() {
  timeout 5s bash -c 'echo stop > "$0/request"' "$lab"
}
trap stop_source INT
cat "$lab/output" &
wait $! || wait $!
WRAPPER
chmod 755 "$lab/source"
sudo unshare --net bash -s -- "$lab" "$(id -u)" "$(id -g)" <<'EOF'
set -euo pipefail
cd "$1/integration"
test "$2" -ne 0
test "$2" -ne 65534
test "$3" -ne 0
chgrp 65534 "$1/request" "$1/output"
chmod 660 "$1/request" "$1/output"
ip link set lo up
# The namespace is destroyed on exit. Only the source UID loses new TCP connections.
nft -f - <<'RULES'
table inet otlp_pull_test {
 chain output {
  type filter hook output priority 0; policy accept;
  meta skuid 65534 tcp flags & (syn | ack) == syn counter reject with tcp reset
 }
}
RULES
python3 - <<'PY'
import socket, subprocess
with socket.socket() as listener:
    listener.bind(("127.0.0.1", 0))
    listener.listen()
    port = listener.getsockname()[1]
    probe = """import socket,sys
try:
    socket.create_connection(("127.0.0.1", int(sys.argv[1])), 2)
except ConnectionRefusedError:
    sys.exit(0)
sys.exit(1)"""
    subprocess.run(["setpriv","--reuid=65534","--regid=65534","--clear-groups",
                    "python3","-c",probe,str(port)],check=True)
    print("Source UID could not initiate a TCP connection to a listening socket")
PY
blocked() {
  nft list chain inet otlp_pull_test output | awk '/counter packets/ {for (i=1;i<=NF;i++) if ($i=="packets") print $(i+1)}'
}
# Each isolated test starts exactly one Source. Its launcher runs as
# 65534 from the outset and reads only the supplied synthetic config.
run_source() {
  timeout --kill-after=5s 95s setpriv --reuid=65534 --regid=65534 --clear-groups --no-new-privs \
    env -i PATH=/usr/bin:/bin bash -c '
      set -eu
      {
        read -r config
        read -r SOURCE
        read -r INGRESS
        read -r SOURCE_METRICS_PORT
      } < "$1/request"
      export SOURCE INGRESS SOURCE_METRICS_PORT
      "$1/collector" --config "$config" > "$1/output" 2>&1 &
      pid=$!
      trap "kill -TERM $pid 2>/dev/null || true" EXIT
      trap "exit 1" TERM
      command=$(timeout 90s head -n1 "$1/request")
      test "$command" = stop
      kill -TERM "$pid"
      wait "$pid"
      trap - EXIT
    ' _ "$1"
}
# Keep the privileged shell limited to namespace setup and counter reads.
probe=$(blocked)
test "$probe" -gt 0
timeout --kill-after=5s 90s setpriv --reuid="$2" --regid="$3" --clear-groups --no-new-privs \
  env -i PATH=/usr/bin:/bin TMPDIR="$1/integration" \
  OTLP_PULL_COLLECTOR="$1/collector" OTLP_PULL_SOURCE_BINARY="$1/source" \
  OTLP_PULL_ISOLATED=1 ./check -test.v -test.failfast &
check=$!
trap 'kill "$check" 2>/dev/null || true' EXIT

# The Push control runs first. Each test must start and stop its own Source.
run_source "$1"
push=$(blocked)
test "$push" -gt "$probe"
run_source "$1"
wait "$check"
trap - EXIT
pull=$(blocked)
echo "Rejected SYNs: probe=$probe push=$push pull=$pull"
test "$pull" -eq "$push"
EOF
