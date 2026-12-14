#!/usr/bin/env bash
# Run just the install helpers in a temporary filesystem, without root or network.
set -eu
root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
mkdir -p "$root/etc/systemd/system" "$root/usr/local/v2node" "$root/usr/bin" "$root/pkg"
script_dir=$(cd "$(dirname "$0")" && pwd)
sed -n '/^VERSION_ARG=/,/^arch=$(uname -m)/p; /^check_status() {/,/^install_v2node() {/p' "$script_dir/install.sh" |
    sed -e '/^install_v2node() {/d' -e "s|/usr/local/v2node|$root/usr/local/v2node|g" \
        -e "s|/etc/systemd/system|$root/etc/systemd/system|g" -e "s|/etc/v2node|$root/etc/v2node|g" -e "s|/usr/bin/v2node|$root/usr/bin/v2node|g" > "$root/helpers"
source "$root/helpers"
release=debian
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
