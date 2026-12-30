#!/usr/bin/env bash
# Upgrade a machine that runs an older release, in every way an operator can,
# and check that it stays one v2node with the same files and nodes.
# <old> is a release tag, or "upstream" for a machine that never ran ours.
# Usage: upgrade_test.sh <old> build <binary>    before a release
#        upgrade_test.sh <old> release <new tag> with the published files
# It changes /etc and /usr/local, so it only runs on a CI machine, as root.
set -euo pipefail
[[ "${CI:-}" == true && $EUID == 0 ]] || { echo "CI only" >&2; exit 1; }
old=$1 mode=$2 new=$3
if [[ $mode == build ]]; then tag=v0.4.20; else tag=$new; fi
repo=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
export tmp
trap 'code=$?; [[ $code == 0 ]] || { paths; journalctl -u v2node -n 30 --no-pager; }; kill $(jobs -p) 2>/dev/null; exit $code' EXIT
paths() { find / \( -path /proc -o -path /sys -o -path /home -o -path "$tmp" -o -path /var/lib/systemd -o -path /tmp -o -path /root \) -prune -o -name '*v2node*' -print | sort; }

# Ports stay below 32768: Linux hands out the ones above to outgoing
# connections, and a restarting node may find its port taken for a minute.
cat > "$tmp/panel.py" <<'PY'
import json, os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse, parse_qs
class Panel(BaseHTTPRequestHandler):
    def reply(self):
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        node = int(parse_qs(urlparse(self.path).query).get("node_id", ["0"])[0])
        body = {}
        order = os.environ["tmp"] + "/order"
        if "/config" in self.path:
            body = {"protocol": "vless", "network": "tcp", "listen_ip": "127.0.0.1", "server_port": 17200 + node,
                    "base_config": {"push_interval": 60, "pull_interval": 60}}
        elif "/user" in self.path:
            body = {"users": [{"id": 1, "uuid": "11111111-1111-4111-8111-111111111111", "speed_limit": 0, "device_limit": 0}]}
        elif "/node/stats" in self.path and node == 1 and os.path.exists(order):
            body = {"commands": [json.load(open(order))]}
            os.remove(order)
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
    do_GET = do_POST = reply
    def log_message(self, *args): pass
ThreadingHTTPServer(("127.0.0.1", 17200), Panel).serve_forever()
PY
python3 "$tmp/panel.py" &

# While $tmp/old exists the scripts are those of the old release.
mkdir "$tmp/pkg" "$tmp/bin"
if [[ $mode == build ]]; then
    cp "$new" "$tmp/pkg/v2node"
    echo data > "$tmp/pkg/geoip.dat"
    echo data > "$tmp/pkg/geosite.dat"
    (cd "$tmp/pkg" && zip -q "$tmp/release.zip" ./*)
fi
cat > "$tmp/bin/curl" <<CURL
#!/bin/bash
[[ "\$*" != *v-50.me* ]] || exit 0
if [[ -e "$tmp/old" ]]; then exec $(command -v curl) "\${@/huzgnm\/v2node\/main/huzgnm/v2node/$old}"; fi
out=/dev/stdout
for ((i = 1; i <= \$#; i++)); do [[ "\${!i}" != -o ]] || { i=\$((i + 1)); out=\${!i}; }; done
case "\$*" in
    *releases/latest*) echo '{"tag_name":"$tag"}' ;;
    *.zip*) if [[ $mode == build ]]; then cat "$tmp/release.zip" > "\$out"; else exec $(command -v curl) "\$@"; fi ;;
    *huzgnm/v2node/main/script/v2node.sh*) cat "$repo/script/v2node.sh" > "\$out" ;;
    *huzgnm/v2node/main/script/install.sh*) cat "$repo/script/install.sh" > "\$out" ;;
    *) exit 1 ;;
esac
CURL
chmod +x "$tmp/bin/curl"
export PATH="$tmp/bin:$PATH"

listening() { for id in $(seq $nodes); do (exec 3<>"/dev/tcp/127.0.0.1/1720$id") 2>/dev/null || return 1; done; }
wait_for() { for _ in $(seq "$1"); do "${@:2}" && return 0; sleep 1; done; echo "timed out: ${*:2}" >&2; return 1; }
check() {
    wait_for 15 listening
    diff <(echo "$before") <(paths)
    [[ -z $(find /usr/local/v2node /etc/v2node -name '.*') ]]
    [[ $(pgrep -xc v2node) == 1 ]]
    [[ $(systemctl show v2node -p NRestarts --value) == 0 ]]
    [[ $(grep -c '"NodeID"' /etc/v2node/config.json) == "$nodes" ]]
    echo "ok: $1"
}

ours() { bash "$repo/script/install.sh" --api-host "$1" --node-id "$2" --api-key "$3" --report-key k < /dev/null > /dev/null; }

touch "$tmp/old"
source=huzgnm/v2node version=$old key=(--report-key k)
if [[ $old == upstream ]]; then source=wyx2685/v2node version=v0.4.8 key=(); fi
if [[ $old == v0.4.7 ]]; then key=(); fi
curl -fsSL "https://raw.githubusercontent.com/$source/main/script/install.sh" -o "$tmp/install-old.sh"
# The upstream installer only takes one node.
if [[ $old == upstream ]]; then nodes=1; else nodes=2; fi
for id in $(seq $nodes); do
    bash "$tmp/install-old.sh" $version --api-host http://127.0.0.1:17200 --node-id $id --api-key our-key "${key[@]}" > /dev/null
done
rm "$tmp/old"
/usr/local/v2node/v2node version | grep -F "$version"
before=$(paths)
echo "$before"
check "installed $old"
settings() {
    # v0.4.7 had no report key yet, the install command adds it.
    if [[ $old == v0.4.7 ]]; then
        python3 -c 'import json; c = json.load(open("/etc/v2node/config.json")); [n.pop("MosvpnKey", 0) for n in c["Nodes"]]; print(json.dumps(c))'
    else
        cksum /etc/v2node/config.json
    fi
}
config=$(settings)

if [[ $old == upstream ]]; then
    # Such a machine moves to our build with the panel's install command.
    ours http://127.0.0.1:17200 1 our-key
    ours http://127.0.0.1:17200 2 our-key
    nodes=2
    config=$(settings)
elif [[ $mode == release ]]; then
    # The Update button: the old agent downloads and installs by itself.
    echo "{\"id\":\"1\",\"type\":\"update\",\"ref\":\"$new\"}" > "$tmp/order"
    updated() { /usr/local/v2node/v2node version | grep -wF "$new" > /dev/null; }
    wait_for 120 updated
    sleep 5
else
    # The same steps as the old agent: swap the binary, restart.
    install -m 755 "$tmp/pkg/v2node" /usr/local/v2node/v2node.new
    mv /usr/local/v2node/v2node.new /usr/local/v2node/v2node
    systemctl restart v2node
fi
check "update from the panel"

# The button again, now with the new agent.
echo '{"id":"2","type":"restart"}' > "$tmp/order"
first=$(systemctl show v2node -p MainPID --value)
restarted() { [[ $(systemctl show v2node -p MainPID --value) != "$first" ]]; }
wait_for 45 restarted
check "restart from the panel"

v2node update "" < /dev/null > /dev/null
check "update from the old menu"
for i in 1 2 3; do v2node update "" < /dev/null > /dev/null; check "update from the new menu, $i"; done
for i in 1 2 3; do systemctl restart v2node; check "restart $i"; done
[[ "$(settings)" == "$config" ]]

for i in 1 2 3; do ours http://127.0.0.1:17200 1 our-key; check "install command again, $i"; done
echo | script -qec "bash $repo/script/install.sh --api-host http://127.0.0.1:17200 --node-id 1 --api-key our-key --report-key k" /dev/null > /dev/null
check "install command by hand, Enter at the question"
[[ "$(settings)" == "$config" ]]
ours http://localhost:17200 1 new-key
check "the panel changed its address and key"
ours http://localhost:17200 2 new-key
check "the same for node 2"
grep -aqF huzgnm/v2node /usr/local/v2node/v2node
grep -qF huzgnm/v2node /usr/bin/v2node
v2node uninstall <<< y > /dev/null
ours http://127.0.0.1:17200 1 our-key
ours http://127.0.0.1:17200 2 our-key
check "uninstall and install again"
echo "upgrade test from $old passed"
