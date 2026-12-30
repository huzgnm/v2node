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

### Several v2node on one machine

The install command asks for a name when it runs in a terminal. Type `hido`
to get a separate `v2node-hido` with its own command, service,
`/usr/local/v2node-hido` and `/etc/v2node-hido`, or press Enter for the
suggested one. Use one name per panel: a single v2node tells its nodes apart
by ID only, so two panels with the same node ID would replace each other.
Nodes on one machine need different ports. `--name hido` skips the question.
Updates never ask. Chosen names need v0.4.20 or later.

If the machine already has a v2node that was not installed from this
repository and serves another panel, the installer leaves it alone and uses
the next free name: `v2node1`, `v2node2` and so on. The name applies to
the command, the service, `/usr/local/v2node1` and `/etc/v2node1`. Later
installs for the same panel find that one again. Give the nodes ports that
the other v2node does not use. This needs v0.4.19 or later.

Add `--name v2node` to replace the other one.

## Logging on small VPS instances

New configs and configs without a log section default to `"Level": "none"`
and `"Access": "none"`. The old installer's complete default block
`{"Level":"warning","Output":"","Access":"none"}` also disables agent and
Xray logs on startup and reload. This works after a binary-only update
without rewriting the file. A manually entered identical block has the
same effect. Other explicit levels and file destinations are preserved.
Heartbeats and traffic reports continue while logging is off.

The installer discards stdout and sends stderr to the systemd journal on
new installs and upgrades of the unmodified legacy unit. Startup errors
and runtime crashes remain visible in `journalctl -u v2node.service`.
Custom units and drop-ins are preserved. A binary-only update leaves the
unit unchanged.

For temporary warnings in the journal, replace the entire `Log` object
with `{"Level":"warning"}` and ensure the service routes stderr to the
journal. To turn logging off again, use
`{"Level":"none","Output":"","Access":"none"}`. Systemd can still record
service lifecycle events.

By default, low-disk cleanup covers v2node log files and update leftovers.
For dedicated hosts, set `Environment=V2NODE_MANAGE_HOST_LOGS=1` under
`[Service]` in a drop-in created with `systemctl edit v2node`
to also configure journald limits and rsyslog filtering, and allow journal
vacuuming and package cache cleanup if space is still low. Existing system
settings from earlier installations are left in place.

An explicit `"Nodes": []` stops all listeners and keeps the process idle.
With file watching enabled, adding nodes resumes service. A missing or invalid
node list is rejected during reload.

## Nodes with no users

A successful panel response with `{"users":[]}` revokes all users on that
node, including the last one. The node can start or reload with no users
and keeps polling for new ones. A cached HTTP 304 leaves access unchanged.
HTTP errors, missing or null lists, malformed responses and lists containing
only invalid records do not revoke existing users. Panels should return an
error if they cannot fetch users, since an empty array is authoritative.

## 构建
``` bash
GOEXPERIMENT=jsonv2 go build -v -o build_assets/v2node -trimpath -ldflags "-X 'github.com/wyx2685/v2node/cmd.version=$version' -s -w -buildid="
```

## Stars 增长记录

[![Stargazers over time](https://starchart.cc/wyx2685/v2node.svg?variant=adaptive)](https://starchart.cc/wyx2685/v2node)
