# WarpDeck 转发调优

从 v0.0.4 起，SOCKS 容量、等待队列、缓冲和超时可以独立调整。无需重编译镜像。先按现有负载留出容器资源，再调整转发参数，最后用同一类请求对比调整前后的数据。

- [设置并发和资源](#示例同时处理较多短连接)
- [参数表](#socks-参数) · [完整配置](#完整配置示例) · [容量估算](#容量怎么估算)
- [升级与验收](#旧部署升级与验收) · [排障](#排障顺序) · [回退](#回退)
- [对照实验](#对照实验与引擎选择) · [配置生命周期和架构](ARCHITECTURE.md)

## 两处配置，各自生效

| 配置 | 控制内容 | 生效方式 |
|---|---|---|
| 部署目录的 `.env` 和 `compose.yaml` | 容器内存、内存与 Swap 合计、进程及线程数 | 使用新版 Compose 模板或移植对应的三行变量，执行 `docker compose up -d --no-deps warp` 重建服务 |
| 容器内 `/var/lib/warpdeck/config.json` | SOCKS 监听、来源、并发、队列、转发缓冲、TCP 和超时 | `config set` 只保存。执行 `warpdeck reload` 后应用。完整文件也可用 `config apply FILE` |

### 判断需要执行的操作

| 变化 | 操作 |
|---|---|
| 维护者修改 `compose.yaml` 资源回退值 | 改模板即可。旧部署先检查已有 `.env` 和 shell 覆盖，再按需合并。实际资源限制改变时才需要重新创建服务，单独 restart 不会载入新限制 |
| 维护者修改仓库 `config.example.json` | Dockerfile 会把此文件复制到 `/etc/warpdeck/default.json`。推送 main 后等 GitHub Actions 重新构建并发布镜像，按提交号拉取验证 |
| 空状态卷首次启动 | 入口脚本在 `config.json` 缺失时复制镜像模板。新模板明确写入 128 并发和 128 队列 |
| 已有状态卷 | 更换镜像保留现有配置，重启优先使用 `applied.json`。只改运行参数时，按下文保存、验证并 reload，无需构建镜像或重建容器 |
| 当前值已经符合目标 | 只做验收。不要为同步默认值中断服务 |

资源紧张时可以在 `.env` 显式使用 `256m`、`384m`、`96`，同时把 `socks.max_connections` 调到 32、`socks.backlog` 调到 0 来恢复旧版容量策略。缩容时先降低并发并验证实测峰值能留出余量，再缩减容器资源。保留自定义的端口、来源和出口策略。

**升级前**备份部署文件和状态卷中的 `config.json`、`applied.json`。保留镜像摘要、端口绑定、卷名、来源限制和注册身份。更换镜像、重建容器或应用 SOCKS 变更会中断现有代理连接。使用独立管理通道，选择可中断的维护时间。

从旧部署升级时，合并下列字段到已有的 `services.warp` 下。只替换镜像不会让旧版写死的 Compose 数值读取环境变量。

```yaml
mem_limit: ${WARPDECK_MEM_LIMIT:-512m}
memswap_limit: ${WARPDECK_MEMSWAP_LIMIT:-640m}
pids_limit: ${WARPDECK_PIDS_LIMIT:-256}
```

## 示例：同时处理较多短连接

下列数值与新模板一致。新部署无需重复填写。旧部署若要显式固定这些上限，将 [示例环境变量](.env.example) 合并进现有 `.env`，保留 `WARPDECK_IMAGE` 及其他设置。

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

确认容器恢复健康。仅当 SOCKS 参数需要调整时，从下面两种方式中选一种。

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
| `socks.max_connections` | 首次 128 | 3proxy 活动连接上限，必填，范围 1–2147483647 |
| `socks.backlog` | 首次 128 | 省略或写 0 沿用 3proxy 的 `1 + floor(max_connections / 8)`，也可单独指定 1–2147483647。Linux 会按容器的 `somaxconn` 截断 |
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

## 完整配置示例

场景为宿主机上的应用使用本机代理，Docker 桥接网关为 `172.28.80.1`。先核实实际容器网关。地址不同时请替换白名单中的示例地址。此示例仅发布给宿主机，禁用网关转发，启用双栈 WARP。若来自其他容器的请求也要接入，按需增加确切来源。

Compose 的 `ports` 段应只保留所需的发布规则。下例左边的 40000 是宿主机端口，右边的 1080 对应 JSON 的 `socks.port`。已有部署继续使用已有映射。

```yaml
ports:
  - "127.0.0.1:40000:1080/tcp"
```

```json
{
  "version": 2,
  "mode": "proxy",
  "socks": {
    "listen": "::",
    "port": 1080,
    "allowed_sources": ["127.0.0.1/32", "::1/128", "172.28.80.1/32"],
    "max_connections": 128,
    "backlog": 128,
    "buffer_bytes": 0,
    "tcp_nodelay": false,
    "tcp_keepalive": false,
    "timeouts": {
      "byte_short": 1, "byte_long": 5,
      "string_short": 30, "string_long": 60,
      "connection_short": 180, "connection_long": 1800,
      "dns": 15, "chain": 60, "connect": 15, "connectback": 5
    },
    "resolution": "prefer_ipv6",
    "udp": true
  },
  "gateway": {
    "interface": "eth0",
    "allowed_sources": [],
    "tcp_mss": 1220,
    "masquerade": {"ipv4": true, "ipv6": true}
  },
  "egress": {"ipv4": "warp", "ipv6": "warp"}
}
```

将完整示例保存为部署目录内的 `candidate.json`，按需编辑。以下命令先验证再导入，最后一条会立即切换配置。只调整已有服务的两个参数时，优先使用前面的 `config set` 方法，避免用示例中的白名单替换现有策略。

```sh
docker compose cp ./candidate.json warp:/tmp/warpdeck-candidate.json
docker compose exec -T warp warpdeck config validate /tmp/warpdeck-candidate.json
docker compose exec -T warp warpdeck config apply /tmp/warpdeck-candidate.json
```

如果需要 UDP，客户端还要能访问代理应答中返回的地址和动态 UDP 端口。这里的 TCP 端口映射只供控制连接和 TCP 请求使用。请从实际客户端另测 UDP。

## 容量怎么估算

- **持续并发**：观察同一时刻保持打开的连接数。一次页面加载可能触发多次连接，长轮询和视频也会占用连接槽。每分钟发起 120 次请求不代表需要 120 个并发槽。
- **瞬时排队**：应用短时间来不及 accept 时，内核会暂存已建立连接。若并发有余量但出现溢出，可优先增大 backlog。若活动连接已经持续占满，单独延长队列可能让请求等得更久。
- **线程预算**：3proxy 按连接使用工作线程。假设非工作线程峰值为 50，目标并发为 128，基础预算就约为 178，还需要给健康检查、管理命令和波动留余量。256 是这一示例的试用值。
- **内存预算**：同时观察 RSS、cgroup 的 `memory.current`、`memory.peak` 和 Swap。文件缓存也会被计入 cgroup。假设每条连接每个方向都使用 32 KiB 缓冲，128 路仅这部分约为 8 MiB。该估算未计入协议栈、线程栈、WARP 和其他进程，不能用作容器内存上限。
- **文件描述符**：每条 TCP 转发至少涉及客户端和上游两个套接字，另有监听、DNS 和日志等开销。若出现 `too many open files`，先查看进程实际软上限，再决定是否需要 Compose 的 `ulimits.nofile`。

## 旧部署升级与验收

以下命令假设服务名是 `warp`，部署目录使用 `compose.yaml`。如果平时使用 `-p`、`-f` 或 `--env-file`，每一步都继续使用相同参数，避免创建第二套项目或卷。先检查 `config_in_sync`，如有未应用配置，单独保存并确认是否要保留。

### 1. 保存基线

备份放在本机私有目录，避免上传环境变量、状态或来源信息。若使用额外的覆盖文件，也一并备份。

```sh
set -eu
umask 077
backup=$(mktemp -d "$HOME/warpdeck-backup.XXXXXXXX")
printf '备份目录 %s\n' "$backup"
cp compose.yaml "$backup/"
if [ -f .env ]; then cp .env "$backup/"; fi
cid=$(docker compose ps -q warp)
test -n "$cid"
docker compose exec -T warp warpdeck status --json > "$backup/status-before.json"
docker compose cp warp:/var/lib/warpdeck/config.json "$backup/config.json"
docker compose cp warp:/var/lib/warpdeck/applied.json "$backup/applied.json"
docker inspect -f '{{.Image}}' "$cid" > "$backup/image-id"
docker image tag "$(cat "$backup/image-id")" "warpdeck:rollback-$(basename "$backup")"
docker inspect -f '{{range .Mounts}}{{println .Destination .Name}}{{end}}' "$cid"
docker inspect -f '{{range .NetworkSettings.Networks}}{{println .Gateway}}{{end}}' "$cid"
```

以上针对已经成功应用过配置的实例。若缺失 `applied.json`，先核实当前启动和注册状态。上面的命令仅保留业务回退所需的文件。按 [README 的升级说明](README.md#日常维护与升级)另行私密备份两个数据卷，升级继续使用原身份卷。

### 2. 核对并升级

合并上述 Compose 变量和 `.env`。保留并更新原来的镜像设置。先拉取并核对镜像，再在维护时间重建。若镜像引用使用固定 digest，应从目标版本的 `RepoDigests` 取得新值。

```sh
docker compose config --quiet
docker compose config --images
docker compose pull warp
docker compose up -d --no-deps --pull never warp
docker inspect -f '{{.State.Health.Status}} {{.HostConfig.Memory}} {{.HostConfig.MemorySwap}} {{.HostConfig.PidsLimit}}' "$(docker compose ps -q warp)"
docker compose exec -T warp warpdeck status --json
```

采用上述 512/640/256 示例时，Docker 返回的数值应为 `536870912 671088640 256`。如果仍是旧值，检查模板是否还是固定数字、是否有同名 shell 环境变量或 Compose 覆盖文件。确认启动成功后再应用 SOCKS 参数。

### 3. 验收

```sh
docker compose exec -T warp warpdeck status --json
docker compose exec -T warp ss -lnt
docker compose exec -T warp sh -c 'cat /proc/$(cat /run/warpdeck/proxy.pid)/limits'
docker compose exec -T warp sh -c 'cat /sys/fs/cgroup/pids.events /sys/fs/cgroup/memory.events'
```

最后两条分别用于运行中的 SOCKS 和 cgroup v2 环境。下面是字段示意，数字用于说明读法。

```json
{
  "config_in_sync": true,
  "socks": "running",
  "socks_capacity": {
    "max_connections": 128,
    "requested_backlog": 128,
    "somaxconn": 4096,
    "counters": {
      "ListenDrops": 0,
      "ListenOverflows": 0,
      "pids.current": 45,
      "pids.peak": 90,
      "pids.max": 256,
      "memory.current": 201326592,
      "memory.peak": 268435456,
      "memory.max": 536870912,
      "memory.swap.current": 0
    }
  }
}
```

实际 `ss -lnt` 中，LISTEN 行的 Recv-Q 表示当前排队数，Send-Q 显示监听队列上限。看到 `0 128` 表示采样时等待数为 0，上限为 128。没有 `socks_capacity` 时，检查是否为纯网关模式、工作进程是否已就绪以及镜像版本。

按前面示例的本机端口测试两个地址族。命令只显示出口类型，若实际使用其他端口，应替换 40000。

```sh
curl -fsS --max-time 15 --socks5-hostname 127.0.0.1:40000 https://1.1.1.1/cdn-cgi/trace | grep '^warp='
curl -gfsS --max-time 15 --socks5-hostname 127.0.0.1:40000 'https://[2606:4700:4700::1111]/cdn-cgi/trace' | grep '^warp='
```

两个地址族都选 WARP 时，预期都是 `warp=on` 或 `warp=plus`。随后在真实应用上复测曾经触发超时的负载，比较前后的握手超时和容器计数增量。记录观察窗口、请求数及 P95。低负载下健康检查通过只能证明当时可用。

## 排障顺序

| 症状 | 先核对 | 下一步 |
|---|---|---|
| 显示配置合法，行为没变 | `config_in_sync` 和 `config_error` | 确认是否只保存未 reload，或应用失败后恢复了旧设置 |
| 宿主机队列很大，代理仍超时 | 进入服务容器看监听队列和溢出增量 | 结合并发、线程和上游响应分开排查 |
| `pids.events` 的 max 增长 | 活跃和峰值线程、`pids.max` | 先提高任务额度或降低并发目标 |
| 内存 max 事件增长 | 回收、Swap、OOM、转发延迟 | 判断是否持续承压，避免同时扩大所有缓冲 |
| 大部分请求正常，域名偶发慢 | 同时比较 IP 目标与域名目标 | 检查 DNS 及地址族可用性，保留相同出口对照 |
| 监听队列无溢出，远端仍慢 | 同一路径真实请求、WARP 连通性和目标响应 | 继续排查出口及目标，避免盲目加大 backlog |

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

### 运行中回退到升级前配置

如果新服务可用，在同一个终端中使用前面设置的 `backup`。换终端后，先将变量恢复为实际备份目录。确认目录里是这次升级前的记录。

```sh
test -s "$backup/applied.json"
docker compose cp "$backup/applied.json" warp:/tmp/warpdeck-previous.json
docker compose exec -T warp warpdeck config validate /tmp/warpdeck-previous.json
docker compose exec -T warp warpdeck config apply /tmp/warpdeck-previous.json
docker compose exec -T warp warpdeck status --json
```

这会把旧的已应用配置同时写入请求文件和已应用文件。原先未应用的修改仍保存在备份中的 `config.json`，请另行比对，避免意外应用。只想恢复转发参数时，可以在确认状态后停在此处。

### 同时回退镜像

先恢复备份中的 Compose 文件、环境文件及覆盖文件。若升级前没有 `.env`，将此次新增的环境文件移到备份目录，保留后来新增的其他业务变量。确认还在原项目名和相同的卷上。下面的示例适用于通过 `WARPDECK_IMAGE` 指定镜像的模板。

```sh
rollback_image="warpdeck:rollback-$(basename "$backup")"
test "$(docker image inspect -f '{{.Id}}' "$rollback_image")" = "$(cat "$backup/image-id")"
WARPDECK_IMAGE="$rollback_image" docker compose config --images
# 核对上一步输出包含回退镜像，再执行重建。
WARPDECK_IMAGE="$rollback_image" docker compose up -d --no-deps --pull never warp
docker compose exec -T warp warpdeck status --json
```

命令前的变量仅对这一次命令生效。验证恢复后，把确定的镜像引用持久化到自己的部署配置，并重新跑两种地址族的验收。若新服务已经无法启动，先停止该服务，在维护窗口通过原状态卷恢复备份的两份文件，再用旧镜像启动。不要在监督进程仍运行时直接覆盖 `applied.json`。
