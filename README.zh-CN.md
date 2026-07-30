# time-sync-cli

面向机器人、工控机与嵌入式 Linux 的时间同步 CLI/TUI。通过简单的角色化配置，隐藏 chrony / linuxptp 的复杂细节。

**语言：** [English](README.md) · [简体中文](README.zh-CN.md)

## 功能

| 命令 | 作用 |
|------|------|
| `timesync doctor` | 检测 OS、systemd、依赖二进制、网卡、PTP 硬件时间戳 |
| `timesync status` | 角色感知健康仪表板、纯文本或 JSON 输出 |
| `timesync wait-ready` | 等待整体同步健康状态稳定 |
| `timesync api` | 提供状态、就绪、SSE 事件、指标与可选控制作业 |
| `timesync apply auto\|master\|client` | 应用 NTP/PTP 角色配置，支持 `--dry-run` 和备份 |
| `timesync repair-clock` | 系统时间回到 epoch 后，用 RTC 恢复系统时钟和 PHC |
| `timesync publish-gm-time-properties` | 在 PTP master 上对齐 PHC 并发布有效 GM UTC 偏移 |
| `timesync guard-ptp` | 周期性守卫：管理 `phc2sys`、回写 RTC、恢复 PTP master |
| `timesync tui` | 交互式方向键配置 |

预编译二进制和 `.deb`/`.rpm` 包见 [GitHub Releases](https://github.com/alexzhang1030/time-sync-cli/releases)。

## NTP 与 PTP

| | NTP | PTP |
|---|---|---|
| 时钟 | 系统时钟（`CLOCK_REALTIME`） | 网卡 PHC，再同步到系统时钟 |
| 典型精度 | 毫秒 | 微秒（需硬件时间戳） |
| 上游 | NTP 服务器 / pool | PTP Grandmaster |
| 后端 | chrony | linuxptp（`ptp4l`、`phc2sys`） |
| 特殊网卡 | 否 | 是 |

## 角色

| 角色 | NTP | PTP | 适用场景 |
|------|-----|-----|----------|
| `auto` | 客户端 → 互联网 pool | 可选监测（`--ptp`） | 有公网的边缘设备；不会静默成为 master |
| `master` | 对 CIDR 提供 NTP 服务 | 可选 Grandmaster（`--ptp`） | 工位/子网本地时间源 |
| `client` | 客户端 → `--source` | 可选 Slave（`--ptp`） | 跟随指定上游 |

### 示例

```bash
# auto（安全默认）
sudo timesync apply auto --iface <auto-iface> --ntp-pool pool.ntp.org

# NTP master
sudo timesync apply master --iface <master-iface> \
  --ntp-pool cn.pool.ntp.org --ntp-serve-cidr <ptp-cidr>

# PTP Grandmaster
sudo timesync apply master --iface <master-iface> --ptp \
  --ntp-pool cn.pool.ntp.org --ntp-serve-cidr <ptp-cidr>

# PTP Slave
sudo timesync apply client --iface <slave-a-iface> --source <master-ip> --ptp

# 预览变更，不实际执行
timesync apply master --dry-run --iface <master-iface> --ptp
```

先确认 PTP 硬件支持：

```bash
timesync doctor
```

## 时钟链路

典型 Linux 设备有三类时钟：

1. **系统时钟**（`CLOCK_REALTIME`）— 墙钟时间
2. **网卡 PHC** — 网卡上的 PTP 硬件时钟
3. **RTC** — 主板电池备份时钟

`timesync` 的协调方式：

- **NTP 角色：** chrony 校准系统时钟，并通过 `rtcsync` 周期性写回 RTC。
- **PTP Master：** chrony 提供可信系统时间；`phc2sys` 以系统时钟为参考驯服 PHC；`ptp4l` 把 PHC 提供给客户端。
- **PTP Client：** `ptp4l` 在 PHC 上跟随 Grandmaster；`phc2sys` 以 PHC 为参考驯服系统时钟。

在 PTP Master 上，`timesync` 只在 `phc2sys` 把 PHC 对齐到 `System + TAI–UTC` 后，才会发布 `currentUtcOffsetValid=1`。以下场景会自动完成发布：

- `timesync repair-clock`（master）
- `timesync publish-gm-time-properties`
- 周期性 `timesync guard-ptp` 检测到 valid 位丢失时

## 状态查看

```bash
timesync status                  # TTY 仪表板
timesync status --output plain   # 日志/管道稳定纯文本
timesync status --output json    # 结构化输出
```

报告包含：已配置角色、时钟来源链路、NTP/PTP 健康度、systemd unit 状态、PHC/RTC 残差。

## 就绪信号、钩子与 HTTP API

整体就绪状态复用 `timesync status` 的角色感知健康模型。默认五秒稳定窗口用于吸收收敛过程中的短暂波动。

### 脚本与 systemd 等待

```bash
sudo timesync wait-ready --timeout 2m --stable-for 5s
sudo timesync wait-ready --timeout 2m --stable-for 5s --output json
```

退出码 `0` 表示同步就绪。超时或取消返回非零退出码，并携带最后一次整体健康状态。

通过 `ExecStartPost` 配置本机完成钩子：

```ini
[Unit]
Description=Start robot workload after time synchronization is ready
After=network-online.target chrony.service ptp4l.service phc2sys.service
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/bin/timesync wait-ready --timeout 2m --stable-for 5s
ExecStartPost=/usr/local/bin/on-timesync-ready
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
```

### 调用 HTTP 接口

发行版软件包包含通过 Unix socket 提供服务的加固 observer：

```bash
sudo systemctl enable --now timesync-api.service
curl --unix-socket /run/timesync/api.sock \
  http://localhost/v1/status
curl --unix-socket /run/timesync/api.sock \
  --include http://localhost/v1/readiness
curl --unix-socket /run/timesync/api.sock \
  --no-buffer http://localhost/v1/events
curl --unix-socket /run/timesync/api.sock \
  http://localhost/metrics
```

| 接口 | 契约 |
|------|------|
| `GET /v1/status` | 状态可用时返回 HTTP `200`；状态采集待完成或失败时返回 HTTP `503` |
| `GET /v1/readiness` | 就绪时返回 HTTP `200`；收敛中、降级、失锁、`unmanaged` 或状态不可用时返回 HTTP `503` |
| `GET /v1/events` | Server-Sent Events：`snapshot`、`ready`、`lost` 与游标重放 |
| `GET /metrics` | Prometheus 文本指标 |

就绪快照与事件封装使用 `1.1` schema，嵌套状态报告使用 `1.2`
schema。事件 ID 格式为 `<boot_id>:<sequence>`。客户端重连时通过
`Last-Event-ID` 获取保留的状态转换与当前快照。服务默认每秒采集一次状态，
所有调用方共享缓存结果，每 15 秒发送 SSE keepalive，并允许 32 个并发事件
客户端。

开发环境可启动回环监听：

```bash
sudo timesync api --listen 127.0.0.1:8080
```

跨主机调用可通过 SSH 端口转发复用 SSH 认证：

```bash
ssh -L 8080:127.0.0.1:8080 <host>
curl -i http://127.0.0.1:8080/v1/readiness
```

网络监听需要显式授权：

```bash
sudo timesync api --listen 0.0.0.0:8080 --allow-remote
```

网络监听前端应配置带认证的 TLS 代理或同等级保护链路。

显式启用的控制面提供带 Bearer 认证的持久化 apply 和 rollback 作业。
请求默认执行 dry-run；实际执行还需要确认字段与唯一幂等键。完整调用方式见
[API 指南](docs/api.md)与[运维手册](docs/runbook.md)。

## 从 epoch 时钟回退中恢复

当系统时钟回到 ~1970 时，用 RTC 快速启动，再交给 PTP 收敛：

```bash
sudo timesync repair-clock
# 或显式指定网卡
sudo timesync repair-clock --iface eth0
```

PTP Master 还会额外等待 PHC 对齐并发布 GM 时间属性。

## 实现原理

```
┌─────────────┐     ┌──────────┐     ┌─────────────────────────────┐
│   timesync  │────▶│  planner │────▶│ /etc/timesync-cli/*.conf    │
│  CLI / TUI  │     │ (dry-run)│     │ systemd units and drop-ins  │
└─────────────┘     └──────────┘     └─────────────────────────────┘
       │                                        │
       ▼                                        ▼
┌─────────────┐                        ┌────────────────┐
│   doctor    │                        │ chrony         │  NTP
│   status    │                        │ ptp4l + phc2sys│  PTP
└─────────────┘                        └────────────────┘
```

1. **`doctor`** — 检测 OS、systemd、二进制、网卡、`ethtool -T` PTP 能力。
2. **`apply --dry-run`** — 按角色渲染 chrony/ptp4l/phc2sys 配置和 systemd unit。
3. **`apply`** — 备份已有文件，写入配置，保存 `state.json`，重载 systemd，重启服务。
4. **`status`** — 读取 systemd、`chronyc`、`pmc`、PHC/RTC 采样和 `state.json`。
5. **`guard-ptp`** — 每 5 秒运行一次，保持 `phc2sys` 状态与健康度一致。

生成文件：

```
/etc/timesync-cli/
├── chrony.conf
├── ptp4l.conf
├── phc2sys.conf
├── state.json
└── backups/

/etc/systemd/system/
├── chrony.service.d/timesync-cli.conf
├── ptp4l.service
├── phc2sys.service
├── timesync-ptp-guard.service
└── timesync-ptp-guard.timer
```

## 命令

```bash
timesync doctor
timesync status [--output auto|fancy|plain|json]
sudo timesync wait-ready [--timeout 2m] [--stable-for 5s] [--output plain|json]
sudo timesync api [--listen 127.0.0.1:8080 | --unix-socket PATH] [--allow-remote]
sudo timesync api --unix-socket PATH --enable-control --control-token-file PATH
timesync apply auto [--iface eth0] [--ntp-pool pool.ntp.org] [--ptp] [--dry-run] [--yes]
timesync apply master --iface eth0 [--ptp] [--ntp-serve-cidr CIDR] [--dry-run] [--yes]
timesync apply client --iface eth0 --source <host> [--ptp] [--dry-run] [--yes]
sudo timesync repair-clock [--iface eth0]
sudo timesync publish-gm-time-properties [--config PATH] [--timeout 30s]
sudo timesync guard-ptp
timesync tui
timesync rollback
timesync uninstall [--dry-run] [--yes]
```

`apply` 需要 root，覆盖前会自动备份。覆盖非 `timesync` 创建的文件时，TTY 会提示确认，CI 中需加 `--yes`。

## 安装

### 预编译二进制

```bash
curl -fsSL -o timesync https://github.com/alexzhang1030/time-sync-cli/releases/latest/download/timesync-linux-amd64
chmod +x timesync
sudo install -m 0755 timesync /usr/bin/timesync
```

ARM64 把 `amd64` 换成 `arm64`。

### 发行版包

```bash
# Debian/Ubuntu
curl -fsSL https://raw.githubusercontent.com/alexzhang1030/time-sync-cli/main/scripts/install-deb.sh | bash

# 卸载
curl -fsSL https://raw.githubusercontent.com/alexzhang1030/time-sync-cli/main/scripts/uninstall.sh | bash
```

Tagged release 同时提供 `.deb` 和 `.rpm` 产物。

### 从源码构建

```bash
go build -o timesync ./cmd/timesync
sudo install -m 0755 timesync /usr/bin/timesync
```

## 依赖

- 带 systemd 的 Linux
- `chrony`
- `linuxptp`（`ptp4l`、`phc2sys`），PTP 角色需要
- `ethtool`，用于 PTP 硬件能力检测

## 开发

```bash
go test ./...
go test -race ./internal/api ./internal/control ./internal/readiness ./internal/cmd ./pkg/timesyncclient
go vet ./...
go build -o timesync ./cmd/timesync
```

集成资料：

- [API 指南](docs/api.md)
- [运维手册](docs/runbook.md)
- [安全模型](docs/security.md)
- [OpenAPI 契约](api/openapi.json)
- [AsyncAPI 事件契约](api/asyncapi.json)
- [发布清单](docs/release-checklist.md)

## 许可证

MIT
