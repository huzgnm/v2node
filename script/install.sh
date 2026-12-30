#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
yellow='\033[0;33m'
plain='\033[0m'

# check root
[[ $EUID -ne 0 ]] && echo -e "${red}错误：${plain} 必须使用root用户运行此脚本！\n" && exit 1

# check os
if [[ -f /etc/redhat-release ]]; then
    release="centos"
elif cat /etc/issue | grep -Eqi "alpine"; then
    release="alpine"
elif cat /etc/issue | grep -Eqi "debian"; then
    release="debian"
elif cat /etc/issue | grep -Eqi "ubuntu"; then
    release="ubuntu"
elif cat /etc/issue | grep -Eqi "centos|red hat|redhat|rocky|alma|oracle linux"; then
    release="centos"
elif cat /proc/version | grep -Eqi "debian"; then
    release="debian"
elif cat /proc/version | grep -Eqi "ubuntu"; then
    release="ubuntu"
elif cat /proc/version | grep -Eqi "centos|red hat|redhat|rocky|alma|oracle linux"; then
    release="centos"
elif cat /proc/version | grep -Eqi "arch"; then
    release="arch"
else
    echo -e "${red}未检测到系统版本，请联系脚本作者！${plain}\n" && exit 1
fi

########################
# 参数解析
########################
VERSION_ARG=""
API_HOST_ARG=""
NODE_ID_ARG=""
API_KEY_ARG=""
# Per-node key for the MosVPN heartbeat, handed over by the panel's install
# command so the panel can tell which node is calling.
REPORT_KEY_ARG=""
# Service name. By default v2node, or v2node1, v2node2... when somebody else's
# v2node already lives on this machine. The operator can pick another one, to
# keep several panels apart on one machine.
NAME_ARG=""
name=v2node

# hido -> v2node-hido, 2 -> v2node2. The fixed start keeps the command and the
# service from replacing other software. Fails on anything else.
normalize_name() (
    LC_ALL=C
    n=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
    if [[ "$n" =~ ^[0-9]+$ ]]; then n="v2node$n"; fi
    if [[ -n "$n" && "$n" != v2node* ]]; then n="v2node-$n"; fi
    [[ ${#n} -le 32 && "$n" =~ ^v2node([0-9]*|-[a-z0-9]+(-[a-z0-9]+)*)$ ]] || exit 1
    echo "$n"
)

parse_args() {
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --api-host|--node-id|--api-key|--report-key|--name)
                if [[ $# -lt 2 || "$2" == --* ]]; then
                    echo "Missing value for $1" >&2
                    exit 1
                fi ;;
        esac
        case "$1" in
            --api-host)
                API_HOST_ARG="$2"; shift 2 ;;
            --node-id)
                NODE_ID_ARG="$2"; shift 2 ;;
            --api-key)
                API_KEY_ARG="$2"; shift 2 ;;
            --report-key)
                REPORT_KEY_ARG="$2"; shift 2 ;;
            --name)
                NAME_ARG="$2"; shift 2 ;;
            -h|--help)
                echo "用法: $0 [版本号] [--api-host URL] [--node-id ID] [--api-key KEY] [--report-key KEY] [--name hido]"
                exit 0 ;;
            --*)
                echo "未知参数: $1"; exit 1 ;;
            *)
                # 兼容第一个位置参数作为版本号
                if [[ -z "$VERSION_ARG" ]]; then
                    VERSION_ARG="$1"; shift
                else
                    shift
                fi ;;
        esac
    done
    if [[ -n "$API_HOST_ARG$NODE_ID_ARG$API_KEY_ARG$REPORT_KEY_ARG" ]]; then
        if [[ -z "$API_HOST_ARG" || -z "$API_KEY_ARG" || ! "$NODE_ID_ARG" =~ ^[1-9][0-9]*$ ]]; then
            echo "Provide --api-host, --api-key and a positive --node-id together" >&2
            exit 1
        fi
    fi
    if [[ -n "$NAME_ARG" ]] && ! NAME_ARG=$(normalize_name "$NAME_ARG"); then
        echo "--name takes letters without accents, digits and dashes, for example hido" >&2
        exit 1
    fi
}

arch=$(uname -m)

if [[ $arch == "x86_64" || $arch == "x64" || $arch == "amd64" ]]; then
    arch="64"
elif [[ $arch == "aarch64" || $arch == "arm64" ]]; then
    arch="arm64-v8a"
elif [[ $arch == "s390x" ]]; then
    arch="s390x"
else
    echo "Unsupported architecture: $arch" >&2
    exit 1
fi

if [[ "$(getconf LONG_BIT)" != 64 ]]; then
    echo "本软件不支持 32 位系统(x86)，请使用 64 位系统(x86_64)，如果检测有误，请联系作者"
    exit 2
fi

# os version
if [[ -f /etc/os-release ]]; then
    os_version=$(awk -F'[= ."]' '/VERSION_ID/{print $3}' /etc/os-release)
fi
if [[ -z "$os_version" && -f /etc/lsb-release ]]; then
    os_version=$(awk -F'[= ."]+' '/DISTRIB_RELEASE/{print $2}' /etc/lsb-release)
fi

if [[ x"${release}" == x"centos" ]]; then
    if [[ ${os_version} -le 6 ]]; then
        echo -e "${red}请使用 CentOS 7 或更高版本的系统！${plain}\n" && exit 1
    fi
    if [[ ${os_version} -eq 7 ]]; then
        echo -e "${red}注意： CentOS 7 无法使用hysteria1/2协议！${plain}\n"
    fi
elif [[ x"${release}" == x"ubuntu" ]]; then
    if [[ ${os_version} -lt 16 ]]; then
        echo -e "${red}请使用 Ubuntu 16 或更高版本的系统！${plain}\n" && exit 1
    fi
elif [[ x"${release}" == x"debian" ]]; then
    if [[ ${os_version} -lt 8 ]]; then
        echo -e "${red}请使用 Debian 8 或更高版本的系统！${plain}\n" && exit 1
    fi
fi

install_base() {
    # 优化版本：批量检查和安装包，减少系统调用
    need_install_apt() {
        local packages=("$@")
        local missing=()
        
        # 批量检查已安装的包
        local installed_list=$(dpkg-query -W -f='${Package}\n' 2>/dev/null | sort)
        
        for p in "${packages[@]}"; do
            if ! echo "$installed_list" | grep -q "^${p}$"; then
                missing+=("$p")
            fi
        done
        
        if [[ ${#missing[@]} -gt 0 ]]; then
            echo "安装缺失的包: ${missing[*]}"
            apt-get update -y >/dev/null 2>&1
            DEBIAN_FRONTEND=noninteractive apt-get install -y "${missing[@]}" >/dev/null 2>&1
        fi
    }

    need_install_yum() {
        local packages=("$@")
        local missing=()
        
        # 批量检查已安装的包
        local installed_list=$(rpm -qa --qf '%{NAME}\n' 2>/dev/null | sort)
        
        for p in "${packages[@]}"; do
            if ! echo "$installed_list" | grep -q "^${p}$"; then
                missing+=("$p")
            fi
        done
        
        if [[ ${#missing[@]} -gt 0 ]]; then
            echo "安装缺失的包: ${missing[*]}"
            yum install -y "${missing[@]}" >/dev/null 2>&1
        fi
    }

    need_install_apk() {
        local packages=("$@")
        local missing=()
        
        # 批量检查已安装的包
        local installed_list=$(apk info 2>/dev/null | sort)
        
        for p in "${packages[@]}"; do
            if ! echo "$installed_list" | grep -q "^${p}$"; then
                missing+=("$p")
            fi
        done
        
        if [[ ${#missing[@]} -gt 0 ]]; then
            echo "安装缺失的包: ${missing[*]}"
            apk add --no-cache "${missing[@]}" >/dev/null 2>&1
        fi
    }

    # 一次性安装所有必需的包
    if [[ x"${release}" == x"centos" ]]; then
        # 检查并安装 epel-release
        if ! rpm -q epel-release >/dev/null 2>&1; then
            echo "安装 EPEL 源..."
            yum install -y epel-release >/dev/null 2>&1
        fi
        need_install_yum wget curl unzip tar cronie socat ca-certificates
        update-ca-trust force-enable >/dev/null 2>&1 || true
    elif [[ x"${release}" == x"alpine" ]]; then
        need_install_apk wget curl unzip tar socat ca-certificates
        update-ca-certificates >/dev/null 2>&1 || true
    elif [[ x"${release}" == x"debian" ]]; then
        need_install_apt wget curl unzip tar cron socat ca-certificates
        update-ca-certificates >/dev/null 2>&1 || true
    elif [[ x"${release}" == x"ubuntu" ]]; then
        need_install_apt wget curl unzip tar cron socat ca-certificates
        update-ca-certificates >/dev/null 2>&1 || true
    elif [[ x"${release}" == x"arch" ]]; then
        echo "更新包数据库..."
        pacman -Sy --noconfirm >/dev/null 2>&1
        # --needed 会跳过已安装的包，非常高效
        echo "安装必需的包..."
        pacman -S --noconfirm --needed wget curl unzip tar cronie socat ca-certificates >/dev/null 2>&1
    fi
}

# Whether the v2node installed as $1 belongs to somebody else. One that comes
# from this repository is always ours: updating or adding a node must never
# create a second copy on our own machines.
foreign_instance() {
    local bin="/usr/local/$1/v2node" conf="/etc/$1/config.json" menu="/usr/bin/$1"
    local unit="/etc/systemd/system/$1.service" init="/etc/init.d/$1" host="${API_HOST_ARG%/}"
    # Our uninstaller leaves the menu script behind.
    if [[ -e "$bin" ]] && grep -aqF 'huzgnm/v2node' "$bin"; then return 1; fi
    if [[ -e "$menu" ]] && grep -qF 'huzgnm/v2node' "$menu"; then return 1; fi
    # An upstream build that serves the same panel gets replaced by ours.
    if [[ -n "$host" && -f "$conf" ]] &&
        grep -qF -e "\"$host\"" -e "\"$host/\"" -e "\"$API_KEY_ARG\"" "$conf"; then return 1; fi
    [[ -e "$bin" || -e "$conf" || -e "$menu" || -e "$unit" || -e "$init" ]]
}

# Every v2node on this machine, ours or not.
installed_names() {
    local path n
    for path in /etc/v2node*/config.json /usr/local/v2node*/v2node; do
        n=$(basename "$(dirname "$path")")
        if [[ -e "$path" && "$(normalize_name "$n")" == "$n" ]]; then echo "$n"; fi
    done | sort -u
}

panels_of() {
    grep -oE '"ApiHost"[[:space:]]*:[[:space:]]*"[^"]*"' "/etc/$1/config.json" 2>/dev/null |
        sed -E 's/.*"([^"]*)"$/\1/; s#/$##' | sort -u | tr '\n' ' '
}

serves_panel() {
    local host="${API_HOST_ARG%/}"
    [[ -n "$host" && " $(panels_of "$1")" == *" $host "* ]]
}

# Never touch another person's v2node: take the next free name instead.
choose_instance() {
    local i
    if [[ -n "$NAME_ARG" ]]; then
        name="$NAME_ARG"
        return 0
    fi
    for i in $(installed_names); do
        if serves_panel "$i" && ! foreign_instance "$i"; then
            name="$i"
            return 0
        fi
    done
    for i in "" 1 2 3 4 5 6 7 8 9; do
        name="v2node$i"
        if ! foreign_instance "$name"; then
            if [[ -n "$i" ]]; then
                echo -e "${yellow}MosVPN: máy này đã có v2node của người khác, giữ nguyên. Bản của mình dùng tên ${name}.${plain}"
            fi
            return 0
        fi
    done
    echo "No free name from v2node to v2node9, choose one with --name" >&2
    return 1
}

interactive() { [[ -t 0 ]]; }

# Let the operator pick the name when a node is added by hand. Updates and
# scripts never get here, they keep the name choose_instance found.
ask_name() {
    local i answer picked default="$name" panels
    if [[ -n "$NAME_ARG" || -z "$API_HOST_ARG" ]] || ! interactive; then return 0; fi
    echo
    for i in $(installed_names); do
        if foreign_instance "$i"; then
            echo "  $i: của người khác"
        else
            echo "  $i: $(panels_of "$i")"
        fi
    done
    panels=$(panels_of "$name")
    if [[ -n "$panels" ]] && ! serves_panel "$name" && ! grep -qF -- "\"$API_KEY_ARG\"" "/etc/$name/config.json"; then
        # One v2node tells its nodes apart by ID only, so sharing it between
        # panels can replace a node. Never do that on a plain Enter.
        default=""
        echo -e "${yellow}MosVPN: $name đang chạy panel khác. Gõ tên mới để cài riêng.${plain}"
        echo -e "${yellow}Gõ $name thì node này vào chung, trùng ID $NODE_ID_ARG là thay mất node cũ.${plain}"
    fi
    echo "Đặt tên cho v2node này, ví dụ gõ hido thì thư mục là /usr/local/v2node-hido"
    while true; do
        read -rp "Tên${default:+ (Enter = $default)}: " answer || { echo "No name given" >&2; return 1; }
        answer="${answer:-$default}"
        if ! picked=$(normalize_name "$answer"); then
            echo "Chỉ dùng chữ không dấu, số và dấu gạch ngang."
        elif foreign_instance "$picked"; then
            echo "$picked là của người khác, chọn tên khác."
        else
            name="$picked"
            echo -e "${green}MosVPN: dùng tên ${name}.${plain}"
            return 0
        fi
    done
}

# The first release that can run as $name. Older ones restart the service named
# "v2node" and read its config.
first_release() {
    case "$name" in
        v2node) echo 0 ;;
        v2node-*) echo 20 ;;
        *) echo 19 ;;
    esac
}

supports_name() {
    local major minor patch
    if [[ "$name" == v2node ]]; then return 0; fi
    IFS=. read -r major minor patch <<< "${1#v}"
    (( major > 0 || minor > 4 || (minor == 4 && patch >= $(first_release)) ))
}

# 0: running, 1: not running, 2: not installed
check_status() {
    [[ -f "/usr/local/$name/v2node" ]] || return 2
    if [[ "$release" == alpine ]]; then
        service "$name" status >/dev/null 2>&1 && return 0
    else
        systemctl is-active --quiet "$name" && return 0
    fi
    return 1
}

generate_v2node_config() {
    mkdir -p "/etc/$name" || return 1
    "/usr/local/$name/v2node" node add --config "/etc/$name/config.json" \
        --api-host "$1" --node-id "$2" --api-key "$3" --report-key "${4:-}" || return 1
    restart_and_check
}

restart_and_check() {
    if [[ "$release" == alpine ]]; then
        service "$name" restart || return 1
    else
        systemctl restart "$name" || return 1
    fi
    sleep 2
    if ! check_status; then
        echo "$name failed to start. Check $name status and the config. Logging is off by default." >&2
        return 1
    fi
    echo "$name started"
}

# Stage the download on the same filesystem as the executable. A failed
# download, invalid archive or incompatible binary leaves the current one in place.
install_release() (
    local version_param="$1" url stage file
    if [[ -z "$version_param" || "$version_param" == latest ]]; then
        version_param=$(curl -fsSL --max-time 30 https://api.github.com/repos/huzgnm/v2node/releases/latest |
            sed -nE 's/.*"tag_name"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p')
    fi
    local tag="v${version_param#v}"
    if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        echo "Could not determine a valid release version" >&2
        exit 1
    fi
    if ! supports_name "$tag"; then
        echo "$tag cannot run as $name, v0.4.$(first_release) or later is needed" >&2
        exit 1
    fi
    mkdir -p "/usr/local/$name" "/etc/$name" || exit 1
    stage=$(mktemp -d "/usr/local/$name/.install.XXXXXX") || exit 1
    trap 'rm -rf -- "$stage"' EXIT
    url="https://github.com/huzgnm/v2node/releases/download/${tag}/v2node-linux-${arch}.zip"
    curl -fSL --retry 2 --max-time 300 "$url" -o "$stage/release.zip" || exit 1
    unzip -qo "$stage/release.zip" v2node geoip.dat geosite.dat -d "$stage" || exit 1
    for file in v2node geoip.dat geosite.dat; do
        [[ -f "$stage/$file" && -s "$stage/$file" && ! -L "$stage/$file" ]] || exit 1
    done
    chmod 755 "$stage/v2node" && "$stage/v2node" version || exit 1
    curl -fsSL --max-time 30 https://raw.githubusercontent.com/huzgnm/v2node/main/script/v2node.sh -o "$stage/menu" || exit 1
    [[ -s "$stage/menu" ]] && bash -n "$stage/menu" && chmod 755 "$stage/menu" || exit 1
    for file in geoip.dat geosite.dat; do
        cp "$stage/$file" "/etc/$name/" || exit 1
        mv -f "$stage/$file" "/usr/local/$name/" || exit 1
    done
    mv -f "$stage/menu" "/usr/bin/$name" || exit 1
    mv -f "$stage/v2node" "/usr/local/$name/v2node" || exit 1
)

# Keep operator changes and drop-ins on updates. Only migrate an exact
# copy of the previous installer template to the quiet defaults.
install_systemd_unit() (
    local unit="/etc/systemd/system/$name.service" args=server tmp
    # Spell the config out, so no binary can fall back to the other v2node's.
    if [[ "$name" != v2node ]]; then args="server --config /etc/$name/config.json"; fi
    tmp=$(mktemp "${unit}.XXXXXX") || exit 1
    trap 'rm -f -- "$tmp"' EXIT
    cat > "$tmp" <<EOF || exit 1
[Unit]
Description=$name Service
After=network.target nss-lookup.target
Wants=network.target

[Service]
User=root
Group=root
Type=simple
LimitAS=infinity
LimitRSS=infinity
LimitCORE=infinity
LimitNOFILE=999999
WorkingDirectory=/usr/local/$name/
ExecStart=/usr/local/$name/v2node $args
StandardOutput=null
StandardError=journal
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
EOF
    if [[ -L "$unit" ]]; then exit 0; fi
    if [[ -e "$unit" ]] && ! sed '/^StandardOutput=null$/d; /^StandardError=journal$/d' "$tmp" | cmp -s - "$unit"; then
        exit 0
    fi
    chmod 644 "$tmp" && mv -f "$tmp" "$unit"
)

install_v2node() {
    install_release "$1" || { echo "Failed to install v2node release" >&2; return 1; }
    enable_bbr
    if [[ x"${release}" == x"alpine" ]]; then
        cat <<EOF > "/etc/init.d/$name" || return 1
#!/sbin/openrc-run

name="$name"
description="$name"

command="/usr/local/$name/v2node"
command_args="server --config /etc/$name/config.json"
command_user="root"

pidfile="/run/$name.pid"
command_background="yes"

depend() {
        need net
}
EOF
        chmod +x "/etc/init.d/$name" || return 1
        rc-update add "$name" default || return 1
    else
        install_systemd_unit || return 1
        systemctl daemon-reload || return 1
        systemctl enable "$name" || return 1
    fi

    local first_install=false
    if [[ -n "$API_HOST_ARG" ]]; then
        generate_v2node_config "$API_HOST_ARG" "$NODE_ID_ARG" "$API_KEY_ARG" "$REPORT_KEY_ARG" || return 1
    elif [[ -f "/etc/$name/config.json" ]]; then
        restart_and_check || return 1
    else
        first_install=true
    fi

    echo "------------------------------------------"
    echo -e "管理脚本使用方法: "
    echo "------------------------------------------"
    echo "$name              - 显示管理菜单 (功能更多)"
    echo "$name start        - 启动 v2node"
    echo "$name stop         - 停止 v2node"
    echo "$name restart      - 重启 v2node"
    echo "$name status       - 查看 v2node 状态"
    echo "$name enable       - 设置 v2node 开机自启"
    echo "$name disable      - 取消 v2node 开机自启"
    echo "$name log          - 查看 v2node 日志"
    echo "$name generate     - 生成 v2node 配置文件"
    echo "$name update       - 更新 v2node"
    echo "$name update x.x.x - 更新 v2node 指定版本"
    echo "$name install      - 安装 v2node"
    echo "$name uninstall    - 卸载 v2node"
    echo "$name version      - 查看 v2node 版本"
    echo "------------------------------------------"

    if [[ $first_install == true ]]; then
        read -rp "检测到你为第一次安装 v2node，是否自动生成 /etc/$name/config.json？(y/n): " if_generate
        if [[ "$if_generate" =~ ^[Yy]$ ]]; then
            # 交互式收集参数，提供示例默认值
            read -rp "面板API地址[格式: https://example.com/]: " api_host
            api_host=${api_host:-https://example.com/}
            read -rp "节点ID: " node_id
            node_id=${node_id:-1}
            read -rp "节点通讯密钥: " api_key

            generate_v2node_config "$api_host" "$node_id" "$api_key" || return 1
        else
            echo "${green}已跳过自动生成配置。如需后续生成，可执行: $name generate${plain}"
        fi
    fi
}

# MosVPN: turn on BBR for TCP-based nodes (vless/vmess/trojan/shadowsocks).
# Writes the same file as the agent's "bbr" panel command. Never fails the
# install: a kernel without BBR or a container with a read-only /proc just
# keeps its current setting.
enable_bbr() {
    local conf=/etc/sysctl.d/99-mosvpn-bbr.conf
    local avail=/proc/sys/net/ipv4/tcp_available_congestion_control
    if ! grep -qw bbr "$avail" 2>/dev/null; then
        modprobe tcp_bbr >/dev/null 2>&1
    fi
    if ! grep -qw bbr "$avail" 2>/dev/null; then
        echo -e "${yellow}MosVPN: kernel không hỗ trợ BBR, giữ nguyên $(cat /proc/sys/net/ipv4/tcp_congestion_control 2>/dev/null).${plain}"
        return 0
    fi
    mkdir -p /etc/sysctl.d
    printf "net.core.default_qdisc=fq\nnet.ipv4.tcp_congestion_control=bbr\n" > "$conf"
    sysctl -p "$conf" >/dev/null 2>&1
    if [[ "$(cat /proc/sys/net/ipv4/tcp_congestion_control 2>/dev/null)" == "bbr" ]]; then
        echo -e "${green}MosVPN: đã bật BBR.${plain}"
    else
        echo -e "${yellow}MosVPN: đã ghi $conf nhưng chưa bật được BBR ngay (có thể là container), sẽ có hiệu lực sau khi khởi động lại máy.${plain}"
    fi
    return 0
}

parse_args "$@"
echo -e "${green}开始安装${plain}"
install_base || exit 1
choose_instance || exit 1
ask_name || exit 1
install_v2node "$VERSION_ARG"
