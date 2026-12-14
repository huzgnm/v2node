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

parse_args() {
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --api-host|--node-id|--api-key|--report-key)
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
            -h|--help)
                echo "用法: $0 [版本号] [--api-host URL] [--node-id ID] [--api-key KEY] [--report-key KEY]"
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

# 0: running, 1: not running, 2: not installed
check_status() {
    [[ -f /usr/local/v2node/v2node ]] || return 2
    if [[ "$release" == alpine ]]; then
        service v2node status >/dev/null 2>&1 && return 0
    else
        systemctl is-active --quiet v2node && return 0
    fi
    return 1
}

generate_v2node_config() {
    mkdir -p /etc/v2node || return 1
    /usr/local/v2node/v2node node add --config /etc/v2node/config.json \
        --api-host "$1" --node-id "$2" --api-key "$3" --report-key "${4:-}" || return 1
    restart_and_check
}

restart_and_check() {
    if [[ "$release" == alpine ]]; then
        service v2node restart || return 1
    else
        systemctl restart v2node || return 1
    fi
    sleep 2
    if ! check_status; then
        echo "v2node failed to start. Check v2node status and the config. Logging is off by default." >&2
        return 1
    fi
    echo "v2node started"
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
    mkdir -p /usr/local/v2node /etc/v2node || exit 1
    stage=$(mktemp -d /usr/local/v2node/.install.XXXXXX) || exit 1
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
        cp "$stage/$file" /etc/v2node/ || exit 1
        mv -f "$stage/$file" /usr/local/v2node/ || exit 1
    done
    mv -f "$stage/menu" /usr/bin/v2node || exit 1
    mv -f "$stage/v2node" /usr/local/v2node/v2node || exit 1
)

# Keep operator changes and drop-ins on updates. Only migrate an exact
# copy of the previous installer template to the quiet defaults.
install_systemd_unit() (
    local unit=/etc/systemd/system/v2node.service tmp
    tmp=$(mktemp "${unit}.XXXXXX") || exit 1
    trap 'rm -f -- "$tmp"' EXIT
    cat > "$tmp" <<'EOF' || exit 1
[Unit]
Description=v2node Service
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
WorkingDirectory=/usr/local/v2node/
ExecStart=/usr/local/v2node/v2node server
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
        cat <<EOF > /etc/init.d/v2node || return 1
#!/sbin/openrc-run

name="v2node"
description="v2node"

command="/usr/local/v2node/v2node"
command_args="server"
command_user="root"

pidfile="/run/v2node.pid"
command_background="yes"

depend() {
        need net
}
EOF
        chmod +x /etc/init.d/v2node || return 1
        rc-update add v2node default || return 1
    else
        install_systemd_unit || return 1
        systemctl daemon-reload || return 1
        systemctl enable v2node || return 1
    fi

    local first_install=false
    if [[ -n "$API_HOST_ARG" ]]; then
        generate_v2node_config "$API_HOST_ARG" "$NODE_ID_ARG" "$API_KEY_ARG" "$REPORT_KEY_ARG" || return 1
    elif [[ -f /etc/v2node/config.json ]]; then
        restart_and_check || return 1
    else
        first_install=true
    fi

    echo "------------------------------------------"
    echo -e "管理脚本使用方法: "
    echo "------------------------------------------"
    echo "v2node              - 显示管理菜单 (功能更多)"
    echo "v2node start        - 启动 v2node"
    echo "v2node stop         - 停止 v2node"
    echo "v2node restart      - 重启 v2node"
    echo "v2node status       - 查看 v2node 状态"
    echo "v2node enable       - 设置 v2node 开机自启"
    echo "v2node disable      - 取消 v2node 开机自启"
    echo "v2node log          - 查看 v2node 日志"
    echo "v2node generate     - 生成 v2node 配置文件"
    echo "v2node update       - 更新 v2node"
    echo "v2node update x.x.x - 更新 v2node 指定版本"
    echo "v2node install      - 安装 v2node"
    echo "v2node uninstall    - 卸载 v2node"
    echo "v2node version      - 查看 v2node 版本"
    echo "------------------------------------------"

    if [[ $first_install == true ]]; then
        read -rp "检测到你为第一次安装 v2node，是否自动生成 /etc/v2node/config.json？(y/n): " if_generate
        if [[ "$if_generate" =~ ^[Yy]$ ]]; then
            # 交互式收集参数，提供示例默认值
            read -rp "面板API地址[格式: https://example.com/]: " api_host
            api_host=${api_host:-https://example.com/}
            read -rp "节点ID: " node_id
            node_id=${node_id:-1}
            read -rp "节点通讯密钥: " api_key

            generate_v2node_config "$api_host" "$node_id" "$api_key" || return 1
        else
            echo "${green}已跳过自动生成配置。如需后续生成，可执行: v2node generate${plain}"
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
install_v2node "$VERSION_ARG"
