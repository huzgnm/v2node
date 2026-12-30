#!/usr/bin/env bash
# Run just the install helpers in a temporary filesystem, without root or network.
set -eu
root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
mkdir -p "$root/etc/systemd/system" "$root/usr/local/v2node" "$root/usr/bin" "$root/pkg"
script_dir=$(cd "$(dirname "$0")" && pwd)
sed -n '/^VERSION_ARG=/,/^arch=$(uname -m)/p; /^# Whether the v2node/,/^install_v2node() {/p' "$script_dir/install.sh" |
    sed -E -e '/^install_v2node\(\) \{/d' -e "s#([\" ])/(usr/local|usr/bin|etc)/#\1$root/\2/#g" > "$root/helpers"
source "$root/helpers"
release=debian yellow="" plain=""
arch=64
bin="$root/usr/local/v2node/v2node"
echo old > "$bin"
printf '#!/bin/bash\nexit 0\n' > "$root/pkg/v2node"
echo data > "$root/pkg/geoip.dat"
echo data > "$root/pkg/geosite.dat"
(cd "$root/pkg" && zip -q "$root/release.zip" v2node geoip.dat geosite.dat)

curl() {
    case "$*" in
        *releases/latest*) echo '{"tag_name":"v1.2.3"}' ;;
        *v2node.sh*) cp "$script_dir/v2node.sh" "${!#}" ;;
        *v1.2.3/v2node-linux-64.zip*)
            case "$download" in
                fail) return 22 ;;
                broken) echo invalid > "${!#}" ;;
                ok) cp "$root/release.zip" "${!#}" ;;
            esac ;;
        *) return 1 ;;
    esac
}
for download in fail broken; do
    if install_release "" 2>/dev/null; then exit 1; fi
    [[ $(cat "$bin") == old ]]
done
download=ok
install_release "1.2.3"
cmp "$bin" "$root/pkg/v2node"
[[ -x "$bin" && -x "$root/usr/bin/v2node" ]]
if compgen -G "$root/usr/local/v2node/.install.*" >/dev/null; then exit 1; fi
if (parse_args --api-key) 2>/dev/null; then exit 1; fi
if (parse_args --node-id 1) 2>/dev/null; then exit 1; fi
parse_args --api-host https://example.com --node-id 10 --api-key test
[[ $NODE_ID_ARG == 10 ]]
sleep() { :; }
systemctl() { [[ $1 == restart ]]; }
if restart_and_check 2>/dev/null; then exit 1; fi

unit="$root/etc/systemd/system/v2node.service"
install_systemd_unit
grep -qx 'StandardOutput=null' "$unit"
grep -qx 'StandardError=journal' "$unit"
if grep -q 'V2NODE_MANAGE_HOST_LOGS=1' "$unit"; then exit 1; fi
cp "$unit" "$root/quiet"
sed '/^StandardOutput=/d; /^StandardError=/d' "$root/quiet" > "$unit"
install_systemd_unit
cmp "$unit" "$root/quiet"
sed '/^StandardOutput=/d; /^StandardError=/d; /^ExecStart=/a\
Environment=V2NODE_MANAGE_HOST_LOGS=1
' "$root/quiet" > "$unit"
cp "$unit" "$root/custom"
mkdir -p "$unit.d"
printf '[Service]\nStandardOutput=journal\n' > "$unit.d/debug.conf"
install_systemd_unit
cmp "$unit" "$root/custom"
grep -qx 'StandardOutput=journal' "$unit.d/debug.conf"

# Next to somebody else's v2node ours becomes v2node1. Theirs is not touched.
reset() {
    rm -rf "$root/etc" "$root/usr"
    mkdir -p "$root/etc/systemd/system" "$root/usr/bin" "$root/usr/local"
    NAME_ARG="" API_HOST_ARG="" API_KEY_ARG="" NODE_ID_ARG=""
}
put() { # name, binary, config
    mkdir -p "$root/usr/local/$1" "$root/etc/$1"
    echo "$2" > "$root/usr/local/$1/v2node"
    echo "$3" > "$root/etc/$1/config.json"
    echo "unit of $1" > "$root/etc/systemd/system/$1.service"
    echo "menu $2" > "$root/usr/bin/$1"
}
expect() {
    name=""
    choose_instance >/dev/null
    [[ "$name" == "$1" ]] || { echo "line ${BASH_LINENO[0]}: got $name, want $1" >&2; exit 1; }
}
panel() { API_HOST_ARG=https://panel.test API_KEY_ARG=our-key; }
theirs='{"Nodes":[{"ApiHost":"https://friend.test","ApiKey":"their-key"}]}'
ours='{"Nodes":[{"ApiHost":"https://panel.test/","ApiKey":"our-key"}]}'
other_domain='{"Nodes":[{"ApiHost":"https://panel2.test","ApiKey":"our-key"}]}'

reset; panel; expect v2node
reset; put v2node upstream "$theirs"; expect v2node1
panel; expect v2node1
put v2node1 huzgnm/v2node "$ours"; expect v2node1
API_HOST_ARG=""; expect v2node1
put v2node1 upstream "$theirs"; expect v2node2
# Our own machines keep the name, even if the panel's address and key changed.
reset; put v2node huzgnm/v2node "$theirs"; panel; expect v2node
reset; put v2node huzgnm/v2node "$ours"; expect v2node
panel; expect v2node
reset; put v2node huzgnm/v2node "$other_domain"; panel; expect v2node
reset; put v2node upstream "$ours"; panel; expect v2node
reset; put v2node huzgnm/v2node '{"Nodes":[]}'; panel; expect v2node
reset; echo huzgnm/v2node > "$root/usr/bin/v2node"; panel; expect v2node
# Docker with only the config on the host.
reset; mkdir "$root/etc/v2node"; echo "$theirs" > "$root/etc/v2node/config.json"; expect v2node1
reset; put v2node upstream "$theirs"
(parse_args --name v2node; choose_instance; [[ $name == v2node ]])
(parse_args --name v2node7; choose_instance; [[ $name == v2node7 ]])
(parse_args --name Hido; choose_instance; [[ $name == v2node-hido ]])
(parse_args --name 3; choose_instance; [[ $name == v2node3 ]])
for bad in ../v2node 'v2node 1' v2node1/ v2nodehido v2node- a--b -a 'a;b' 'mở' "$(printf 'a\nb')" abcdefghijklmnopqrstuvwxyz; do
    if (parse_args --name "$bad") 2>/dev/null; then echo "accepted $bad" >&2; exit 1; fi
done

# Several panels on one machine. Later installs find the one of their panel.
reset; put v2node huzgnm/v2node "$theirs"; put v2node-hido huzgnm/v2node "$ours"; panel; expect v2node-hido
reset; put v2node upstream "$theirs"; put v2node-hido huzgnm/v2node "$ours"; panel; expect v2node-hido
API_HOST_ARG=https://panel; expect v2node1

# The question. Answers come from a pipe here, so pretend it is a terminal.
picks() { # answers, wanted name
    name=""
    choose_instance >/dev/null
    ask_name <<< "$1" >"$root/asked" 2>&1 || name=none
    [[ "$name" == "$2" ]] || { echo "line ${BASH_LINENO[0]}: got $name, want $2" >&2; cat "$root/asked" >&2; exit 1; }
}
green=""
reset; panel; interactive() { false; }; picks hido v2node
interactive() { true; }
picks "" v2node; picks hido v2node-hido; picks 2 v2node2; picks V2NODE-Hido v2node-hido
picks $'a b\nmở\nhido' v2node-hido
put v2node huzgnm/v2node "$ours"; picks "" v2node; picks hido v2node-hido
# Another panel never shares a v2node on a plain Enter.
put v2node huzgnm/v2node "$theirs"; NODE_ID_ARG=1
picks "" none; picks $'\nhido' v2node-hido; picks v2node v2node
grep -q 'thay mất node cũ' "$root/asked"
# The panel only moved to another domain.
put v2node huzgnm/v2node "$other_domain"; picks "" v2node
# Somebody else's cannot be picked.
put v2node upstream "$theirs"; picks "" v2node1; picks $'v2node\nhido' v2node-hido
# Updates have no panel arguments and are never asked.
API_HOST_ARG=""; put v2node huzgnm/v2node "$ours"; picks hido v2node
API_HOST_ARG=https://panel.test; NAME_ARG=v2node; picks hido v2node

reset; put v2node upstream "$theirs"
panel; choose_instance >/dev/null
before=$(cd "$root" && find etc usr -type f -exec cksum {} + | sort)
for old in v0.4.18 v0.3.99; do if supports_name $old; then exit 1; fi; done
for new in v0.4.19 v0.4.100 v0.5.0 v1.0.0; do supports_name $new; done
(name=v2node-hido; if supports_name v0.4.19; then exit 1; fi; supports_name v0.4.20)
install_release "1.2.3"
install_systemd_unit
[[ -x "$root/usr/local/v2node1/v2node" && -x "$root/usr/bin/v2node1" && -f "$root/etc/v2node1/geoip.dat" ]]
grep -q "^ExecStart=.*/usr/local/v2node1/v2node server --config /etc/v2node1/config.json$" <(sed "s#$root##g" "$root/etc/systemd/system/v2node1.service")
after=$(cd "$root" && find etc usr -type f ! -path '*v2node1*' -exec cksum {} + | sort)
[[ "$before" == "$after" ]]
echo "installer tests passed"
