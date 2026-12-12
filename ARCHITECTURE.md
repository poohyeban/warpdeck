# WarpDeck 架构与配置生命周期

架构沿用 v0.0.4，新部署的容量默认值见[部署检查表](README.md#先核对容量和版本)。首次部署看 [README](README.md#拉取镜像和首次启动)，并发调优和回退看 [TUNING](TUNING.md)。这里解释一个请求经过哪些进程、配置什么时间生效，以及修改转发实现时需要保留的行为。

## 请求路径

```mermaid
flowchart LR
  host["宿主机应用"] --> published["Docker 绑定端口"]
  published --> socks["3proxy SOCKS5"]
  peer["同网容器"] --> socks
  client["以本容器为网关的客户端"] --> fw["转发规则与来源控制"]
  socks --> mark["本机输出标记"]
  mark --> policy["按 IPv4、IPv6 分别选路"]
  fw --> policy
  policy -->|warp| tunnel["CloudflareWARP"]
  policy -->|native| native["原生出口"]
```

| 模式 | SOCKS5 | 三层转发 | 调优范围 |
|---|---|---|---|
| `proxy` | 开 | 关 | SOCKS 并发、监听队列、缓冲和超时 |
| `gateway` | 关 | 开 | 来源、MSS 和分地址族的地址转换 |
| `both` | 开 | 开 | 两条接入路径同时运行，共用容器资源和出口策略 |

### SOCKS5 请求

1. 宿主机应用连接 Compose 发布的端口。同一 Docker 网络的其他容器也可以直接连接容器端口。两种接入方式的实际来源地址可能不同。
2. 3proxy 在自己的监听套接字上接收请求，使用来源地址控制接入。双栈监听时，生成器同时处理 IPv4 映射地址，避免 IPv6 的 `::/0` 意外放行本应拒绝的 IPv4 来源。
3. TCP CONNECT 在代理端建立上游连接。传入域名时按 `socks.resolution` 选择解析顺序。传入 IP 时使用客户端指定的地址族。UDP ASSOCIATE 使用控制连接和另外分配的 UDP 地址与端口，客户端还必须能到达该地址。
4. 代理以 UID/GID 65534 运行。容器内 nftables 根据套接字所属用户和连接方向标记流量，区分上游请求与返回给接入端的流量。两个地址族分别遵守 `egress.ipv4` 和 `egress.ipv6`。
5. 应用的端到端等待时间包括代理排队、握手、解析、连接上游和目标响应。只测 TCP 端口能否连接会漏掉后面几步。

### 网关转发

网关模式使用内核转发。流量从配置的接口进入后，按来源网段、地址族和选定出口进行过滤。允许的返回流量匹配已有连接。MSS 调节作用于匹配的 TCP SYN，地址转换按 IPv4/IPv6 独立启用。网关流量不经过 3proxy，因此提高 `socks.max_connections` 对纯网关负载没有直接帮助。

容器启动时记录原生网络。若改变 Docker 网络或基础路由，要重建容器取得新快照。单独修改业务 JSON 时不需要、更不应该由容器重写宿主机的默认路由。

## 谁负责什么

| 组件 | 代码入口 | 职责 |
|---|---|---|
| 配置与控制命令 | [main.go](cmd/warpdeck/main.go) | 解析配置版本、检查地址与白名单、原子保存、显式提交变更、汇报状态 |
| SOCKS 参数 | [socks.go](cmd/warpdeck/socks.go) | 可选键校验、超时字段及其顺序、自动队列值、旧配置上设置新键 |
| 3proxy 配置生成 | [proxy_3proxy.go](cmd/warpdeck/proxy_3proxy.go) | 将已校验的参数、双栈白名单和 TCP 选项转换为有序指令 |
| 容量观测 | [capacity.go](cmd/warpdeck/capacity.go) | 读取当前网络命名空间、内核队列上限和 cgroup v2 计数，不会写 sysctl |
| 服务监督 | [entrypoint.sh](entrypoint.sh) | 启动 WARP、应用候选策略、更新服务、处理恢复请求和应用失败 |
| 联网与恢复 | [watchdog.go](cmd/warpdeck/watchdog.go) · [探测](cmd/warpdeck/watchdog_probe.go) · [日志](cmd/warpdeck/watchdog_log.go) | 区分地址族与故障范围，控制重连频率，保留有限诊断信息 |
| 容器预算 | [compose.yaml](compose.yaml) · [.env.example](.env.example) | 端口发布、网络、挂载、权限、内存与任务数量上限 |

3proxy、WARP 和监督进程共享容器限额。业务配置不能自行放宽 Docker 限制。保持这条边界，容器就无需访问宿主机 Docker socket。

## 保存、应用、重启

| 文件 | 生命周期 | 用途 |
|---|---|---|
| `/etc/warpdeck/default.json` | 随镜像发布 | 初始化配置模板 |
| `/var/lib/warpdeck/config.json` | 状态卷 | 已保存的请求，可以尚未应用 |
| `/var/lib/warpdeck/applied.json` | 状态卷 | 上次成功应用的配置，重建或重启后优先恢复 |
| `/run/warpdeck/request.json` | 运行时 | 一次显式应用请求的固定副本 |
| `/run/warpdeck/candidate/` | 运行时 | 待验证和切换的渲染结果 |
| `/run/warpdeck/active/` | 运行时 | 最近一次已应用的 JSON、3proxy、nftables 配置和摘要 |
| `/var/lib/cloudflare-warp/` | 独立身份卷 | WARP 注册和客户端状态，升级时保留 |
| `/var/log/warpdeck/` | 默认绑定到部署目录的 logs | 连接检查、恢复事件及有限故障快照 |

```mermaid
sequenceDiagram
  participant A as 管理员
  participant C as WarpDeck CLI
  participant S as 监督进程
  A->>C: config set
  C->>C: 校验并原子写入 config.json
  A->>C: reload
  C->>C: 读取并校验，固定本次请求
  C->>S: 通知应用
  S->>S: 生成候选文件，比较摘要
  alt 应用成功
    S->>S: 保存 active 和 applied.json
    S-->>C: 确认已应用摘要
  else 应用失败且有上次配置
    S->>S: 尝试恢复上次服务和出口
    S-->>C: 保留错误，报告未同步
  end
```

- `config show` 读取已保存的配置。用 `status --json` 的 `config_in_sync`、`config_error` 和 `socks_capacity` 判断实际状态。
- `config set` 每次校验完整结果并保存。多次保存后只需一次 reload。需要将多个字段作为一次完整请求提交时，使用 `config apply FILE`。
- 应用时检查监听端口、接口和 WARP 注册条件。监督进程比较整份配置、SOCKS 子配置和出口子配置的摘要。相同配置可以跳过重复应用。
- 修改 SOCKS 参数会重启代理进程，已建立的代理会话可能中断。单独调整网关规则且 SOCKS 与出口摘要不变时，监督进程可以保留现有代理进程。
- 修改出口策略时，监督进程先暂停相关流量、停止代理，配置 WARP 和路由后重新启动需要的服务。应用失败会尝试恢复上次运行配置。首次启动没有可恢复配置或恢复也失败时，必须检查容器日志和已保存的配置。
- 自动恢复通过同一个监督进程串行执行。请求携带当时的配置摘要，以免旧探测结果误操作已经切换过的配置。自动恢复不会应用尚未确认的 JSON。

## 设计取舍与替换引擎的条件

v0.0.4 保留 3proxy，并将引擎相关的指令生成从通用配置逻辑中拆出。[对照实验](TUNING.md#对照实验与引擎选择)同时记录了握手、线程和内存。当前镜像只有 3proxy，未提供 `socks.engine` 切换选项。

未来如果接入另一个实现，除了比吞吐，还要在隔离网络中逐项验证：

1. 显式 IPv4、IPv6 与域名目标，两个地址族分别走原生和 WARP 的组合。
2. IPv4 映射地址、空白名单、来源拒绝，以及 TCP CONNECT 和 UDP ASSOCIATE 的一致性。未获允许的来源不得转发有效负载。
3. 以非特权用户启动工作进程，保持上游套接字标记和返回流量选路。确认监听探测、配置更新、故障恢复和关闭流程均能管理新进程。
4. 为不支持的引擎选项给出明确校验错误。不能接受一个字段后静默忽略。验证旧配置、状态输出和恢复路径。
5. 使用相同 CPU、资源上限、地址族、连接批量和超时，在真实 WARP 接入环境复测。比较多轮握手 P95、失败数、有效吞吐和长时间资源峰值。

## 验证入口

```sh
go test -count=1 ./...
go vet ./...
bash tests/route-pipeline.sh
bash tests/recovery-supervisor.sh
docker compose config --quiet
docker build -t warpdeck:ci .
docker run --rm -i --network none --entrypoint sh warpdeck:ci -s < tests/socks-capacity.sh
```

最后一条命令只在一次性容器的回环网络中运行。它检查配置写入和拒绝非法值、生成文件、实际监听队列、SOCKS5 转发和状态输出。真实 WARP 联网、网关 NAT 和外部 UDP 仍需单独验收，参见 [隔离验证](README.md#隔离验证)。
