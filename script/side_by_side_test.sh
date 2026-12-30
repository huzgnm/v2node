#!/usr/bin/env bash
# Install next to somebody else's v2node with real systemd services. It writes
# to /etc and /usr/local, so it only runs on a throwaway CI machine, as root.
set -euo pipefail
[[ "${CI:-}" == true && $EUID == 0 ]] || { echo "CI only" >&2; exit 1; }
for path in /usr/local/v2node /etc/v2node /usr/bin/v2node; do [[ ! -e $path ]]; done
binary=$(realpath "$1")
repo=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'code=$?; [[ $code == 0 ]] || journalctl -u v2node -u v2node1 -u v2node-hido -n 40 --no-pager; kill $(jobs -p) 2>/dev/null; exit $code' EXIT

# Ports stay below 32768: Linux hands out the ones above to outgoing
# connections, and a restarting node may find its port taken for a minute.
# Our panel, and theirs on 17300. Ours asks for one restart, through the heartbeat.
cat > "$tmp/panel.py" <<'PY'
import json, sys
port = int(sys.argv[1])
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
sent = False
class Panel(BaseHTTPRequestHandler):
    def reply(self):
        global sent
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if "/config" in self.path:
            body = {"protocol": "vless", "network": "tcp", "listen_ip": "127.0.0.1", "server_port": port + 1,
                    "base_config": {"push_interval": 60, "pull_interval": 60}}
        elif "/user" in self.path:
            body = {"users": [{"id": 1, "uuid": "11111111-1111-4111-8111-111111111111", "speed_limit": 0, "device_limit": 0}]}
        elif "/node/stats" in self.path and not sent:
            sent = True
            body = {"commands": [{"id": "1", "type": "restart"}]}
        else:
            body = {}
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
    do_GET = do_POST = reply
    def log_message(self, *args): pass
ThreadingHTTPServer(("127.0.0.1", port), Panel).serve_forever()
PY
python3 "$tmp/panel.py" 17200 &
python3 "$tmp/panel.py" 17300 &

# Their v2node: the real one from upstream, serving their panel.
curl -fsSL https://raw.githubusercontent.com/wyx2685/v2node/main/script/install.sh -o "$tmp/upstream.sh"
# With a version, so it does not depend on the GitHub API and its rate limit.
upstream() { bash "$tmp/upstream.sh" v0.4.8 "$@" < /dev/null > "$tmp/upstream.log" 2>&1 || { cat "$tmp/upstream.log"; return 1; }; }
upstream --api-host http://127.0.0.1:17300 --node-id 1 --api-key their-key
pid() { systemctl show "$1" -p MainPID --value; }
theirs() {
    pid v2node
    cksum /usr/local/v2node/* /etc/v2node/* /usr/bin/v2node /etc/systemd/system/v2node.service
}
port_open() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }
listening() { port_open 17201; }
wait_for() { for _ in $(seq "$1"); do "${@:2}" && return 0; sleep 1; done; echo "timed out: ${*:2}" >&2; return 1; }
wait_for 15 port_open 17301
before=$(theirs)

# The installer downloads this build instead of a release.
mkdir "$tmp/pkg" "$tmp/bin"
cp "$binary" "$tmp/pkg/v2node"
echo data > "$tmp/pkg/geoip.dat"
echo data > "$tmp/pkg/geosite.dat"
(cd "$tmp/pkg" && zip -q "$tmp/release.zip" ./*)
cat > "$tmp/bin/curl" <<CURL
#!/bin/bash
if [[ "\$*" == *wyx2685/* ]]; then exec $(command -v curl) "\$@"; fi
case "\$*" in
    *releases/latest*) echo '{"tag_name":"v0.4.20"}' ;;
    *.zip*) cp "$tmp/release.zip" "\${!#}" ;;
    *v2node.sh*) cp "$repo/script/v2node.sh" "\${!#}" ;;
    *install.sh*) cp "$repo/script/install.sh" "\${!#}" ;;
    *) exit 1 ;;
esac
CURL
chmod +x "$tmp/bin/curl"
export PATH="$tmp/bin:$PATH"

bash "$repo/script/install.sh" --api-host http://127.0.0.1:17200 --node-id 1 --api-key our-key --report-key k
wait_for 10 listening
[[ "$(theirs)" == "$before" ]]
[[ $(readlink "/proc/$(pid v2node1)/exe") == /usr/local/v2node1/v2node ]]

echo "== restart from the panel"
first=$(pid v2node1)
restarted() { [[ $(pid v2node1) != "$first" && $(pid v2node1) != 0 ]]; }
wait_for 50 restarted
wait_for 10 listening
[[ "$(theirs)" == "$before" ]]

echo "== update from the menu, a second node"
v2node1 update 0.4.20 > /dev/null
[[ ! -e /usr/local/v2node2 ]]
bash "$repo/script/install.sh" --api-host http://127.0.0.1:17200 --node-id 2 --api-key our-key > /dev/null
[[ $(grep -c '"NodeID"' /etc/v2node1/config.json) == 2 && ! -e /usr/local/v2node2 ]]
[[ "$(theirs)" == "$before" ]]

echo "== they update their own"
ours=$(pid v2node1; cksum /usr/local/v2node1/* /etc/v2node1/* /usr/bin/v2node1)
upstream
wait_for 15 port_open 17301
[[ "$(pid v2node1; cksum /usr/local/v2node1/* /etc/v2node1/* /usr/bin/v2node1)" == "$ours" ]]
before=$(theirs)

echo "== another panel of ours, under a name typed at the question"
python3 "$tmp/panel.py" 17400 &
state() { pid v2node1; cksum /usr/local/v2node1/* /etc/v2node1/* /usr/bin/v2node1 /etc/systemd/system/v2node1.service; }
ours=$(state)
install="bash $repo/script/install.sh --api-host http://127.0.0.1:17400 --node-id 1 --api-key second-key --report-key k"
echo hido | script -qec "$install" "$tmp/typescript" > /dev/null
grep -q "Đặt tên" "$tmp/typescript"
wait_for 15 port_open 17401
[[ $(readlink "/proc/$(pid v2node-hido)/exe") == /usr/local/v2node-hido/v2node ]]
first=$(pid v2node-hido)
restarted() { [[ $(pid v2node-hido) != "$first" && $(pid v2node-hido) != 0 ]]; }
wait_for 50 restarted
v2node-hido update "" < /dev/null > /dev/null
$install < /dev/null > /dev/null
echo | script -qec "$install" /dev/null > /dev/null
wait_for 15 port_open 17401
[[ $(ls -d /usr/local/v2node* | xargs) == "/usr/local/v2node /usr/local/v2node-hido /usr/local/v2node1" ]]
[[ $(grep -c '"NodeID"' /etc/v2node-hido/config.json) == 1 ]]
[[ "$(state)" == "$ours" && "$(theirs)" == "$before" ]]
v2node-hido uninstall <<< y > /dev/null
[[ ! -e /usr/local/v2node-hido && ! -e /etc/v2node-hido && ! -e /etc/systemd/system/v2node-hido.service ]]
[[ "$(state)" == "$ours" && "$(theirs)" == "$before" ]]
listening

echo "== uninstall ours"
v2node1 uninstall <<< y > /dev/null
[[ ! -e /usr/local/v2node1 && ! -e /etc/v2node1 && ! -e /etc/systemd/system/v2node1.service ]]
if listening; then exit 1; fi
[[ "$(theirs)" == "$before" ]]
port_open 17301
echo "side by side test passed"
