#!/usr/bin/env bash
# Install next to somebody else's v2node with real systemd services. It writes
# to /etc and /usr/local, so it only runs on a throwaway CI machine, as root.
set -euo pipefail
[[ "${CI:-}" == true && $EUID == 0 ]] || { echo "CI only" >&2; exit 1; }
for path in /usr/local/v2node /etc/v2node /usr/bin/v2node; do [[ ! -e $path ]]; done
binary=$(realpath "$1")
repo=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'code=$?; [[ $code == 0 ]] || journalctl -u v2node1 -n 30 --no-pager; kill $(jobs -p) 2>/dev/null; exit $code' EXIT

# Their v2node.
mkdir -p /usr/local/v2node /etc/v2node
printf '#!/bin/sh\nexec sleep infinity\n' > /usr/local/v2node/v2node
chmod +x /usr/local/v2node/v2node
echo '{"Nodes":[{"ApiHost":"https://friend.test","NodeID":1,"ApiKey":"their-key"}]}' > /etc/v2node/config.json
echo 'their menu' > /usr/bin/v2node
printf '[Service]\nExecStart=/usr/local/v2node/v2node server\n' > /etc/systemd/system/v2node.service
systemctl daemon-reload
systemctl start v2node
pid() { systemctl show "$1" -p MainPID --value; }
theirs() {
    pid v2node
    cksum /usr/local/v2node/* /etc/v2node/* /usr/bin/v2node /etc/systemd/system/v2node.service
}
before=$(theirs)

# Our panel. It asks for one restart, through the heartbeat.
cat > "$tmp/panel.py" <<'PY'
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
sent = False
class Panel(BaseHTTPRequestHandler):
    def reply(self):
        global sent
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if "/config" in self.path:
            body = {"protocol": "vless", "network": "tcp", "listen_ip": "127.0.0.1", "server_port": 47201,
                    "base_config": {"push_interval": 60, "pull_interval": 60}}
        elif "/user" in self.path:
            body = {"users": []}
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
HTTPServer(("127.0.0.1", 47200), Panel).serve_forever()
PY
python3 "$tmp/panel.py" &

# The installer downloads this build instead of a release.
mkdir "$tmp/pkg" "$tmp/bin"
cp "$binary" "$tmp/pkg/v2node"
echo data > "$tmp/pkg/geoip.dat"
echo data > "$tmp/pkg/geosite.dat"
(cd "$tmp/pkg" && zip -q "$tmp/release.zip" ./*)
cat > "$tmp/bin/curl" <<CURL
#!/bin/bash
case "\$*" in
    *releases/latest*) echo '{"tag_name":"v0.4.19"}' ;;
    *.zip*) cp "$tmp/release.zip" "\${!#}" ;;
    *v2node.sh*) cp "$repo/script/v2node.sh" "\${!#}" ;;
    *install.sh*) cp "$repo/script/install.sh" "\${!#}" ;;
    *) exit 1 ;;
esac
CURL
chmod +x "$tmp/bin/curl"
export PATH="$tmp/bin:$PATH"

listening() { (exec 3<>/dev/tcp/127.0.0.1/47201) 2>/dev/null; }
wait_for() { for _ in $(seq "$1"); do "${@:2}" && return 0; sleep 1; done; echo "timed out: ${*:2}" >&2; return 1; }

bash "$repo/script/install.sh" --api-host http://127.0.0.1:47200 --node-id 1 --api-key our-key --report-key k
wait_for 10 listening
[[ "$(theirs)" == "$before" ]]
[[ $(readlink "/proc/$(pid v2node1)/exe") == /usr/local/v2node1/v2node ]]

echo "== restart from the panel"
first=$(pid v2node1)
restarted() { [[ $(pid v2node1) != "$first" && $(pid v2node1) != 0 ]]; }
wait_for 50 restarted
wait_for 10 listening
[[ "$(theirs)" == "$before" ]]

echo "== update from the menu, a second node, then uninstall"
v2node1 update 0.4.19 > /dev/null
[[ ! -e /usr/local/v2node2 ]]
bash "$repo/script/install.sh" --api-host http://127.0.0.1:47200 --node-id 2 --api-key our-key > /dev/null
[[ $(grep -c '"NodeID"' /etc/v2node1/config.json) == 2 && ! -e /usr/local/v2node2 ]]
[[ "$(theirs)" == "$before" ]]
v2node1 uninstall <<< y > /dev/null
[[ ! -e /usr/local/v2node1 && ! -e /etc/v2node1 && ! -e /etc/systemd/system/v2node1.service ]]
if listening; then exit 1; fi
[[ "$(theirs)" == "$before" ]]
echo "side by side test passed"
