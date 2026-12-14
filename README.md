# v2node
A v2board backend base on moddified xray-core.
一个基于修改版xray内核的V2board节点服务端。

**注意： 本项目需要搭配[修改版V2board](https://github.com/wyx2685/v2board)**

## 软件安装

### 一键安装

```
curl -fsSL https://raw.githubusercontent.com/huzgnm/v2node/main/script/install.sh -o install.sh && bash install.sh
```

The installer downloads a published release from `huzgnm/v2node`. Changes on
`main` reach installed binaries after a release is published and installed.
Use the install command from the MosVPN panel for per-node reporting.
Running it again merges by `NodeID` and preserves other nodes.

## Logging on small VPS instances

New configs and configs without a log section default to `"Level": "none"`
and `"Access": "none"`. This disables agent and Xray logs. Existing explicit
file logging is preserved. To disable it, set the JSON `Log` object to
`{"Level":"none","Output":"","Access":"none"}`. The panel still receives
heartbeats and traffic reports.

The installer sends service stdout and stderr to `null` on new installs and
when upgrading its unmodified systemd template. It preserves custom units and
drop-ins. A binary-only update leaves the service unit unchanged. Check
`v2node status` for service health. To troubleshoot temporarily, set the log
level to `warning` with an empty `Output` and use `systemctl edit v2node` to
add the following settings.

```ini
[Service]
StandardOutput=journal
StandardError=journal
```

Restart the service for unit changes to take effect. After debugging, remove
those two overrides, restore `Level` to `none` and restart the service.
Systemd can still record service lifecycle events.

By default, low-disk cleanup covers v2node log files and update leftovers.
For dedicated hosts, set `Environment=V2NODE_MANAGE_HOST_LOGS=1` under
`[Service]` in a drop-in created with `systemctl edit v2node`
to also configure journald limits and rsyslog filtering, and allow journal
vacuuming and package cache cleanup if space is still low. Existing system
settings from earlier installations are left in place.

An explicit `"Nodes": []` stops all listeners and keeps the process idle.
With file watching enabled, adding nodes resumes service. A missing or invalid
node list is rejected during reload.

## 构建
``` bash
GOEXPERIMENT=jsonv2 go build -v -o build_assets/v2node -trimpath -ldflags "-X 'github.com/wyx2685/v2node/cmd.version=$version' -s -w -buildid="
```

## Stars 增长记录

[![Stargazers over time](https://starchart.cc/wyx2685/v2node.svg?variant=adaptive)](https://starchart.cc/wyx2685/v2node)
