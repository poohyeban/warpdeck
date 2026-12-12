# WarpDeck 转发调优

从 v0.0.4 起，SOCKS 容量、等待队列、缓冲和超时可以独立调整。无需重编译镜像。先按现有负载留出容器资源，再调整转发参数，最后用同一类请求对比调整前后的数据。

## 两处配置，各自生效

| 配置 | 控制内容 | 生效方式 |
|---|---|---|
| 部署目录的 `.env` 和 `compose.yaml` | 容器内存、内存与 Swap 合计、进程及线程数 | 使用新版 Compose 模板或移植对应的三行变量，执行 `docker compose up -d --no-deps warp` 重建服务 |
| 容器内 `/var/lib/warpdeck/config.json` | SOCKS 监听、来源、并发、队列、转发缓冲、TCP 和超时 | `config set` 只保存。执行 `warpdeck reload` 后应用。完整文件也可用 `config apply FILE` |

**升级前**备份部署文件和状态卷中的 `config.json`、`applied.json`。保留镜像摘要、端口绑定、卷名、来源限制和注册身份。更换镜像、重建容器或应用 SOCKS 变更会中断现有代理连接。使用独立管理通道，选择可中断的维护时间。

从旧部署升级时，合并下列字段到已有的 `services.warp` 下。只替换镜像不会让旧版写死的 Compose 数值读取环境变量。

```yaml
mem_limit: ${WARPDECK_MEM_LIMIT:-256m}
memswap_limit: ${WARPDECK_MEMSWAP_LIMIT:-384m}
pids_limit: ${WARPDECK_PIDS_LIMIT:-96}
```

## 示例：同时处理较多短连接

下面是一个起点，适合有额外资源的主机。将 [示例环境变量](.env.example) 合并进现有 `.env`，保留 `WARPDECK_IMAGE` 及其他设置。

```dotenv
WARPDECK_MEM_LIMIT=512m
WARPDECK_MEMSWAP_LIMIT=640m
WARPDECK_PIDS_LIMIT=256
```

合计上限 640 MiB 包含 512 MiB 内存，最多留出 128 MiB Swap。主机必须有可用 Swap。进程限制也包含线程，3proxy、WARP、健康检查和监督程序共享这个预算。给后台任务留余量，避免把并发上限设得和线程额度一样大。资源上限不代表实际常驻占用。

```sh
docker compose config --quiet
docker compose up -d --no-deps warp
docker compose exec -T warp warpdeck status --json
```

确认容器恢复健康，再从下面两种方式中选一种修改 SOCKS 参数。

**直接编辑 JSON** 时，只变更现有 `socks` 对象中的同名字段。以下为片段，保留其他键，尤其是 `listen`、`port` 和 `allowed_sources`。

```json
{
  "max_connections": 128,
  "backlog": 128
}
```

**使用 CLI** 可以避免覆盖其他字段。CLI 将改动写回同一份 JSON，保存多项后一次应用。

```sh
docker compose exec -T warp warpdeck config set socks.max_connections 128
docker compose exec -T warp warpdeck config set socks.backlog 128
```

两种方式都应先校验再应用。

```sh
docker compose exec -T warp warpdeck config validate
docker compose exec -T warp warpdeck reload
docker compose exec -T warp warpdeck status --json
docker compose exec -T warp ss -lnt
```

## SOCKS 参数

保留原有 `version: 2`。新增字段均可省略。旧版 v1 沿用原始校验，使用 CLI 保存时会先规范为 v2。

| 字段 | 缺省值 | 含义 |
|---|---|---|
| `socks.max_connections` | 原示例 32 | 3proxy 活动连接上限，必填，范围 1–2147483647 |
| `socks.backlog` | 0 | 0 沿用 3proxy 的 `1 + floor(max_connections / 8)`，也可单独指定 1–2147483647。Linux 会按容器的 `somaxconn` 截断 |
| `socks.buffer_bytes` | 0 | 0 使用 3proxy 默认缓冲。可指定 4096–1048576 字节。增大会提高并发下的潜在内存占用 |
| `socks.tcp_nodelay` | false | 为客户端和上游 TCP 套接字请求 TCP_NODELAY。可对比小消息延迟和包数 |
| `socks.tcp_keepalive` | false | 为两侧 TCP 请求 SO_KEEPALIVE，探测周期由内核决定 |
| `socks.timeouts` | {} | 仅写要覆盖的项，单位为秒，每项 1–2000000。空对象恢复全部缺省超时 |

布尔值 false 表示不添加该套接字选项。超时对象沿用 [3proxy 指令](https://3proxy.org/doc/man3/3proxy.cfg.3.html)的命名，使用小写键。各项独立校验，拒绝未知键、重复键和 null。

| 超时键 | 默认秒数 | 用途 |
|---|---:|---|
| `byte_short` / `byte_long` | 1 / 5 | 字节读取 |
| `string_short` / `string_long` | 30 / 60 | 字符串读取 |
| `connection_short` / `connection_long` | 180 / 1800 | 短连接和长连接空闲，SOCKS 使用长连接值 |
| `dns` / `chain` | 15 / 60 | DNS 和上级代理读取 |
| `connect` / `connectback` | 15 / 5 | 主动连接和回连 |

例如 `warpdeck config set socks.timeouts.connect 10` 只设置一项。用 `warpdeck config set socks.timeouts '{}'` 清除所有超时覆盖。其他程序等待 SOCKS 握手的超时由各自程序控制。不要用延长等待来掩盖队列溢出。

## 怎样判断是否有效

运行中的 SOCKS 服务会在 `status --json` 增加 `socks_capacity`，以当前应用的配置为准。保存后尚未 reload 时，`config_in_sync` 为 false。Linux 文件不可用或 cgroup 无上限时，相应数字会省略。

- 对比 `max_connections` 和 `requested_backlog`。后者是申请值，用容器内部的 `ss -lnt` 查看实际监听队列上限。宿主机的 Docker 转发端口有另一条队列。
- 在相同使用场景的开始和结束各取一次 `counters.ListenOverflows` 和 `counters.ListenDrops`。两者是整个容器网络命名空间的累计事件，不能相加当作失败请求数。重建容器后重新取基线。
- 看 `pids.peak`、`memory.peak` 离上限还有多少余量，再与上游 SOCKS 握手超时、实际传输成功率和延迟对照。状态中的警告只列出可确定的冲突。
- 排队只能吸收短突发。若长时间并发已满，应先评估工作线程、描述符、内存及出口能力。一次只调整一组相关参数。

## 对照实验与引擎选择

在限制为 1 CPU、仅有回环网络的 Linux amd64 容器内，客户端同时建立 SOCKS5 TCP CONNECT 并校验回显，保持连接到整批结束。每条超时 2 秒。此测试不经过公网或 WARP。

| 96 路突发 | 成功 | 成功请求的 P95 | 监听溢出增量 |
|---|---:|---:|---:|
| 3proxy 1.0.1，32 并发，默认队列 5 | 32/96 | 34 ms | 116 |
| 3proxy，128 并发，默认队列 17 | 96/96 | 1236 ms | 103 |
| 3proxy，128 并发，队列 128 | 96/96 | 49–59 ms，首轮和复测 | 0 |

另做三轮 128 路对照。3proxy 和 sing-box 1.14.6 都全部成功，监听溢出增量为零。3proxy 的 P95 约 74–80 ms，进程约 8 MiB RSS、130 线程。sing-box 约 93–108 ms、61 MiB RSS、8 线程。16 路回环负载下各传 4 MiB 并回读校验，按单向字节计的三轮中位数分别为 170 和 178 MiB/s，样本范围重叠。两者都能转发双栈 TCP 与 UDP，测试中的受限来源均未成功转发。

本版本保留 3proxy。其线程开销随并发增长，部署时须配足线程额度。资源紧张且并发更高的场景值得继续评估 sing-box。回环测试反映这组配置和机器的行为，无法预测公网吞吐。新版的真实 SOCKS 转发和队列检查可在本地镜像中重跑：

```sh
docker run --rm -i --network none --entrypoint sh warpdeck:ci -s < tests/socks-capacity.sh
```

## 回退

回退到 0.0.3 前，先用新版本把新增设置恢复为缺省值并 reload，确认 `config.json` 和 `applied.json` 都不含新增键。也可在停服期间将这两份文件一起还原到升级前备份。旧版本严格拒绝未知键。再恢复原 Compose 限制与镜像摘要，沿用相同数据卷。不要删除注册身份或卷。
