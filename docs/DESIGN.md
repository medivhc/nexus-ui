# nexus-ui 总体设计（W-01 定稿）

> 状态：2026-12-13，W-01 设计评审产出，分支 `w01-design`。
> 上游依据：`README.md`、`docs/coordinator/00-overview.md`、issue #1。
> 本文是实现蓝图，**不是对外契约**。真正的契约是后续 `tests/contract/` 中
> 冻结的 fixture 与 HTTP/JSON 形状；实现可以偏离本文，但必须在同一个 PR 内
> 说明理由并同步修改本文。
>
> 验收口径：W-02 能只依赖本文搭出骨架；W-10～W-13 能按本文并行开发而
> 不需要重新裁决模块边界、数据模型、渲染方式和移动端策略。

---

## 0. 评审结论

### 0.1 一句话结论

nexus-ui 采用 **“Go 单二进制 + 服务端渲染 + 原生前端 + 只读 JSON API”** 的
形态：后端用标准库 `net/http` 与 `html/template` 提供页面，静态资源
`go:embed` 进二进制；数据来自 nexus CLI JSON 与 floweye/tracekit，经统一
适配层落 SQLite，再由拓扑/面板视图层输出**服务端生成的 SVG** 与 JSON；
移动端是同一个站点加 `manifest.webmanifest` + Service Worker，不引入 Node
构建链，不做原生 App。

### 0.2 D1–D3 复核

| 决策 | 原文 | 复核结论 | 落地约束 |
| --- | --- | --- | --- |
| D1 | Go 后端 + 纯前端（无构建链依赖，vanilla/htmx 优先） | **维持，补充边界** | 后端仅用 Go 标准库；唯一非标准库依赖是纯 Go SQLite 驱动（见 D-05）。前端手写 HTML/CSS/JS，不使用 Node/npm/bundler/框架；htmx 仅在需要局部换页时以 vendored 单文件引入，不作为数据刷新主通道。拓扑与图表用服务端 SVG，避免把布局算法搬进浏览器。 |
| D2 | 只读 MVP 起步（不做改配置操作） | **维持，升级为硬约束** | 路由层只注册 `GET/HEAD`；任何写方法统一 `405`。nexus 适配器只允许只读子命令白名单（`ls`、`service ls`、`status`、`manage status`），不执行 `apply/restart/delete` 等变更命令。UI 不出现“保存/下发/重启”入口。 |
| D3 | 手机 `.internal` 直访优先 | **有条件维持** | 同 Wi-Fi/VPN 下 `http://<node>.internal:<port>` 直接访问可用；但 **Service Worker/“添加到主屏幕”要求安全上下文**，纯 HTTP 的 `.internal` 不是安全上下文，PWA 只能降级为普通网页。因此必须提供 `--tls-cert/--tls-key`，推荐用 certwarden 为 `<node>.internal` 签发证书；无 TLS 时页面显式提示“离线缓存不可用”。绑非回环地址时默认强制令牌，否则拒绝启动。 |

### 0.3 骨架必须遵守的硬约束

1. 单二进制、`CGO_ENABLED=0` 可构建；Windows/amd64 与 Android/arm64 不依赖本地 C 工具链。
2. 无 Node 构建步骤；仓库里不出现 `package.json`、`node_modules`、打包产物。
3. 所有页面首屏在不执行 JS 时仍有可读内容（服务端渲染）；JS 只做增强。
4. 拓扑布局在 Go 侧完成且**确定性**：同一输入必须产出逐字节一致的 SVG，供 golden 测试。
5. 数据源失败不能拖垮页面：保留最近一次好快照并标记 `stale`，不返回 500。
6. 只读：没有写路由、没有写命令、没有写数据库之外的副作用。
7. 所有时间以 UTC 毫秒存储，展示时按浏览器本地时区；JSON 时间用 RFC3339。
8. 外部资源零依赖：不引用 CDN、远程字体、统计脚本。

### 0.4 开放问题

见 §12。开放问题不阻塞 W-02 骨架，但 W-10 开始前必须由协调者裁决
P-01（nexus JSON 真实形状）与 P-03（SQLite 驱动依赖审批）。

---

## 1. 目标、非目标与约束

### 1.1 目标用户与场景

| 用户 | 场景 | 成功标准 |
| --- | --- | --- |
| 舰队运维 | 打开一张图看全网设备/服务是否在线 | 3 秒内判断“哪个节点/服务坏了” |
| 值班同学 | 手机上看流量与巡检是否异常 | 单手可完成“总览→异常→详情” |
| 排障同学 | 从拓扑点进节点，定位最近流量/巡检 | 两次点击内看到证据 |
| 发布同学 | 把只读快照发布到静态锚点 | 无后端也能看历史快照 |

### 1.2 非目标（MVP 明确不做）

- 不做配置下发、重启、删除、扩缩容等任何写操作（D2）。
- 不做多租户、细粒度 RBAC；只做单令牌只读访问。
- 不做长期时序数据库/跨月分析；只保留有限窗口（§4.4）。
- 不做原生 Android/iOS App；PWA + WebView 直访即可。
- 不做前端框架、SSR 框架、组件库、暗色主题切换（跟随系统即可）。
- 不做 WebSocket 实时推送；轮询 + ETag 足够覆盖 5–10 秒新鲜度。

### 1.3 非功能指标

| 指标 | 目标 | 验证方式 |
| --- | --- | --- |
| 首屏（4G、冷缓存） | < 1.5 s，HTML < 80 KiB | Playwright throttling |
| 拓扑规模 | 200 节点/1000 边流畅；>300 节点自动聚合 | 基准测试 + 手工 |
| 数据新鲜度 | 拓扑 ≤ 10 s，流量 ≤ 15 s，巡检 ≤ 30 s | 采集间隔 + 页面徽标 |
| API p95 | 本机 < 50 ms（200 节点） | `go test -bench` |
| 二进制 | < 25 MiB（含 SQLite 驱动与静态资源） | release 检查 |
| 可访问性 | WCAG 2.1 AA 关键项；无严重 axe 告警 | Playwright + axe |
| 跨平台 | linux/amd64、windows/amd64、android/arm64 构建通过 | CI 矩阵 |

---

## 2. 总体架构

### 2.1 组件图

```
                 ┌──────────────────────────────────────────────┐
  nexus CLI ────▶│ internal/source/nexuscli                     │
  (JSON)         │  只读命令白名单 · 超时 · 输出上限 · 容错解析 │
                 ├──────────────────────────────────────────────┤
  floweye  ─────▶│ internal/source/floweye    ──┐               │
  (HTTP JSON)    │                              ├─▶ model.Snapshot
  tracekit ─────▶│ internal/source/tracekit   ──┘   （统一模型）│
  (NDJSON/CLI)   │                              │               │
                 └──────────────────────────────┼───────────────┘
                                                ▼
                                   ┌──────────────────────┐
                                   │ internal/collector   │ 定时/去重/降级
                                   └──────────┬───────────┘
                                              ▼
                                   ┌──────────────────────┐
                                   │ internal/store       │ SQLite WAL
                                   │ snapshots/nodes/...  │ 原始+汇总+保留
                                   └──────────┬───────────┘
                                              ▼
              ┌───────────────────────────────┴────────────────────────────┐
              ▼                               ▼                            ▼
   internal/topology              internal/panel                 internal/web
   构图/分层/确定性 SVG          流量聚合/巡检状态/新鲜度      路由/模板/鉴权/ETag
              └───────────────────────────────┬────────────────────────────┘
                                              ▼
                                   web/（embed：HTML/CSS/JS/SW/manifest）
                                              ▼
                                  浏览器 / PWA / Android WebView
```

### 2.2 模块划分

| 包 | 职责 | 不负责 | 对应工作项 |
| --- | --- | --- | --- |
| `cmd/nexus-ui` | 子命令、配置解析、装配、优雅退出 | 业务逻辑 | W-02 |
| `internal/config` | 标志/环境变量、默认值、校验 | 读取远端数据 | W-02 |
| `internal/model` | 统一模型、ID 规范化、枚举、校验 | 执行命令 | W-10 |
| `internal/source` | `Source` 接口、注册表、重试/超时/缓存 | 渲染 | W-10 |
| `internal/source/nexuscli` | nexus CLI 只读适配 | 变更操作 | W-10 |
| `internal/source/floweye` | floweye 查询 API 适配 | 采集侧实现 | W-10 |
| `internal/source/tracekit` | tracekit 查询/统计适配 | 日志存储 | W-10 |
| `internal/store` | SQLite schema、迁移、写入、查询、保留 | HTTP | W-10 |
| `internal/collector` | 调度、去重、singleflight、降级 | 视图格式 | W-10 |
| `internal/topology` | 建图、分层布局、SVG、聚类 | 数据获取 | W-11 |
| `internal/panel` | 流量/巡检视图模型、聚合、阈值 | 通用 HTTP | W-12 |
| `internal/web` | 路由、模板、鉴权、缓存头、错误页 | 布局算法 | W-12/W-13 |
| `web/` | 手写 CSS/JS、SW、manifest、图标 | Go 逻辑 | W-13 |
| `tests/contract` | 固定 JSON fixture 与契约测试 | — | W-10 |
| `tests/e2e` | Playwright 桌面/移动/离线用例 | — | W-15 |

### 2.3 目录结构（W-02 落地）

```
nexus-ui/
├── cmd/nexus-ui/main.go
├── internal/
│   ├── config/config.go
│   ├── model/{model.go,ids.go,normalize.go}
│   ├── source/{source.go,registry.go,http.go}
│   ├── source/nexuscli/{adapter.go,parse.go,exec.go}
│   ├── source/floweye/adapter.go
│   ├── source/tracekit/adapter.go
│   ├── store/{store.go,schema.sql,migrate.go,queries.go,rollup.go}
│   ├── collector/collector.go
│   ├── topology/{graph.go,layout.go,svg.go,cluster.go}
│   ├── panel/{traffic.go,checks.go,freshness.go}
│   └── web/{server.go,routes.go,auth.go,render.go,errors.go}
├── web/
│   ├── templates/{layout.html,dashboard.html,topology.html,panels.html,offline.html}
│   ├── assets/{app.css,app.js,topology.js,panels.js}
│   ├── vendor/htmx.min.js          # 可选，只有用到局部换页时才引入
│   ├── icons/{icon-192.png,icon-512.png,maskable-512.png}
│   ├── manifest.webmanifest
│   └── sw.js
├── tests/{contract,e2e}/
├── docs/{DESIGN.md,PLATFORMS.md}
└── .github/workflows/ci.yml
```

### 2.4 运行时数据流

1. `collector` 为每个启用的数据源各起一个 goroutine，按各自间隔拉取。
2. 适配器把源 JSON 解码为 `model.Snapshot`，校验并规范化。
3. `collector` 为每个源计算规范化内容的 SHA-256；源哈希不变表示该源无变化。
4. 按优先级合并各源 last-good；合并哈希变化时在一个事务内写 `snapshots`、`nodes`、
   `services`、`links`、`flow_samples`、`check_runs`，并更新 `check_state`。
5. HTTP 请求从 store 读取“最近好快照 + 当前新鲜度”，组装视图模型；页面走 `html/template`，API 走 `encoding/json`。
6. 采集失败时保留旧快照，`source_state.last_error` 记录原因，响应带 `stale:true` 与 `warnings`。

### 2.5 并发与背压

- 每个源一个采集 goroutine；同一源的并发请求用 `singleflight` 合并。
- 写入通过容量 64 的有界 channel；满时丢弃**最旧样本**并计数，绝不阻塞 HTTP。
- `store` 只暴露一个 `*sql.DB`，设置 `MaxOpenConns(1)` 写连接与独立只读连接（WAL 下可并发读）。
- HTTP 侧每请求超时 10 s；采集超时 8 s；优雅退出 5 s。

---

## 3. 数据适配层

### 3.1 数据源

| 源 | 传输 | 频率 | 提供 | MVP 状态 |
| --- | --- | --- | --- | --- |
| nexus CLI | `exec` + JSON stdout | 10 s | 节点、服务、链路、巡检状态 | 主源 |
| floweye | HTTP `GET` JSON | 15 s | 节点/接口流量样本 | 可选，未就绪时用 fixture |
| tracekit | CLI `query --format json-array` 或 NDJSON | 30 s | 错误/延迟事件，补充巡检证据 | 可选 |
| replay | 本地 JSON 文件 | 手动/测试 | 固定快照、演示、e2e | 必有 |

> P-01：nexus CLI 的最终 JSON 字段尚未在仓库内固化。本文给出**目标形状**
> 与容错规则；W-10 第一件事是用真实命令输出补 `tests/contract/testdata/`
> fixture，并只改 `internal/source/nexuscli/parse.go` 的映射，不改上层模型。

### 3.2 统一模型

```go
package model

type Snapshot struct {
    SchemaVersion int       `json:"schema_version"`
    GeneratedAt   time.Time `json:"generated_at"`
    Sources       []string  `json:"sources"` // 合并来源，按优先级排序
    Nodes         []Node    `json:"nodes"`
    Services      []Service `json:"services"`
    Links         []Link    `json:"links"`
    Flows         []Flow    `json:"flows,omitempty"`
    Checks        []Check   `json:"checks,omitempty"`
    Warnings      []Warning `json:"warnings,omitempty"`
}

type Node struct {
    ID        string            `json:"id"`          // node:<name> 或 node:addr:<ip>
    Name      string            `json:"name"`        // 展示名，保留原始大小写
    Kind      string            `json:"kind"`        // router|server|vps|phone|relay|unknown
    Tier      int               `json:"tier"`        // 0 边缘入口 … 3 终端；缺省按 Kind 推断
    Status    string            `json:"status"`      // online|degraded|offline|unknown
    Platform  string            `json:"platform"`    // linux/amd64、android/arm64…
    Addresses []Address         `json:"addresses"`
    Labels    map[string]string `json:"labels,omitempty"`
    LastSeen  time.Time         `json:"last_seen"`
    Source    string            `json:"source,omitempty"`
}

type Address struct {
    Family string `json:"family"` // ipv4|ipv6|dns
    Addr   string `json:"addr"`
    Scope  string `json:"scope"`  // public|private|loopback|linklocal
}

type Service struct {
    ID        string    `json:"id"`       // svc:<node-id>@<proto>:<port>:<slug>
    NodeID    string    `json:"node_id"`
    Name      string    `json:"name"`
    Protocol  string    `json:"protocol"` // http|https|tcp|udp|grpc|dns
    Port      int       `json:"port"`
    Status    string    `json:"status"`
    Version   string    `json:"version,omitempty"`
    LastSeen  time.Time `json:"last_seen"`
    Source    string    `json:"source,omitempty"`
}

type Link struct {
    ID     string `json:"id"`     // link:<min(src,dst)>:<max(src,dst)>:<kind>
    Src    string `json:"src"`
    Dst    string `json:"dst"`
    Kind   string `json:"kind"`   // route|tunnel|observed|logical
    Status string `json:"status"`
    Weight int    `json:"weight"` // 1..100，仅影响线宽
}

type Flow struct {
    NodeID    string    `json:"node_id"`
    Iface     string    `json:"iface"`
    TS        time.Time `json:"ts"`
    RxBps     int64     `json:"rx_bps"`
    TxBps     int64     `json:"tx_bps"`
    LatencyMS float64   `json:"latency_ms,omitempty"`
    LossPct   float64   `json:"loss_pct,omitempty"`
    Source    string    `json:"source,omitempty"`
}

type Check struct {
    TargetID  string    `json:"target_id"` // node id 或 service id
    Kind      string    `json:"kind"`      // ping|tcp|http|dns|tls
    Status    string    `json:"status"`    // pass|fail|unknown
    TS        time.Time `json:"ts"`
    LatencyMS float64   `json:"latency_ms,omitempty"`
    Message   string    `json:"message,omitempty"`
    Source    string    `json:"source,omitempty"`
}

type Warning struct {
    Code    string    `json:"code"`
    Source  string    `json:"source"`
    Message string    `json:"message"`
    At      time.Time `json:"at"`
}
```

约定：

- `Status` 是封闭枚举；未知值统一映射为 `unknown`，并追加一条 `W-ENUM` 警告。
- 流量单位统一为 **bit/s**；源若给 bytes/s，适配器乘 8 并记录转换。
- 时延统一毫秒；时间统一 UTC。
- `Labels` 保留源端未知键，供后续筛选，不参与布局。

### 3.3 适配器接口

```go
package source

type Info struct {
    Name      string
    Version   string
    Available bool
    Detail    string
}

type Source interface {
    Name() string
    Probe(ctx context.Context) Info
    Fetch(ctx context.Context) (model.Snapshot, error)
}

type Runner interface { // 便于测试注入
    Run(ctx context.Context, name string, args ...string) (stdout []byte, stderr []byte, err error)
}

type Registry struct {
    sources map[string]Source
}

func (r *Registry) Register(s Source)
func (r *Registry) Get(name string) (Source, bool)
func (r *Registry) All() []Source
```

nexus 适配器草案：

```go
type Adapter struct {
    Bin     string        // 默认 "nexus"
    Runner  source.Runner
    Timeout time.Duration // 默认 8s
    MaxOut  int64         // 默认 8 MiB
}

func (a *Adapter) Fetch(ctx context.Context) (model.Snapshot, error) {
    // 1) nexus ls --json        → nodes
    // 2) nexus service ls --json→ services
    // 3) nexus status --json    → links / health / checks
    // 4) nexus manage status --json（只读子命令）→ 补充标签
    // 任一步失败：返回已有部分 + warning；全部失败才返回 error
}
```

**命令白名单**（字符串数组传参，绝不拼 shell）：

| 命令 | 用途 | 必需 |
| --- | --- | --- |
| `nexus ls --json` | 节点清单 | 是 |
| `nexus service ls --json` | 服务清单 | 是 |
| `nexus status --json` | 健康/链路 | 否 |
| `nexus manage status --json` | 版本/平台等只读元数据 | 否 |

禁止：`manage apply`、`service restart`、`node remove`、任何带 `--yes`/`--force`
的变更命令。白名单在代码常量里，不接受配置文件扩展。

### 3.4 执行与解析安全

- `exec.CommandContext` + `exec.Command` 参数数组；不经过 `sh -c`。
- 子进程环境变量白名单：`PATH`、`HOME`、`LANG`、`TZ=UTC`，以及显式的 `NEXUS_*` 令牌；不继承无关环境。
- 超时 8 s，`WaitDelay` 2 s，超时 kill 进程组（Linux `Setpgid`，Windows Job Object 由 W-10 处理）。
- stdout 上限 8 MiB，stderr 只保留尾部 4 KiB 用于日志；超限按错误处理。
- 解析用 `json.Decoder` + `UseNumber`，禁止 `map[string]any` 直接透传；未知字段忽略但不报错。
- 退出码非 0：把 stderr 摘要写入 `source_state.last_error`，不返回给浏览器原始内容。
- 令牌只从环境变量读，不写日志、不进 argv、不出现在页面。

### 3.5 规范化与合并

| 规则 | 说明 |
| --- | --- |
| 名称 | 去首尾空白；DNS 名转小写并去尾部 `.`；展示保留原始名 |
| 地址 | `netip.ParseAddr` 规范化；IPv4-mapped IPv6 转 IPv4；去重排序 |
| 节点 ID | 有稳定名称用 `node:<小写名>`；否则 `node:addr:<规范化地址>`；ID 不含端口/状态，避免抖动 |
| 服务 ID | `svc:<node-id>@<proto>:<port>:<slug(name)>`；不含 `/`，可直接作为路径参数；同键冲突时保留版本高者并告警 |
| 链路 ID | 两端排序后拼接 + kind；方向由 `src/dst` 保留 |
| 状态映射 | `up/ok/healthy/online→online`；`warn/degraded/partial→degraded`；`down/failed/offline→offline`；其余 `unknown` |
| 合并优先级 | nexus > floweye > tracekit；同字段高优先级覆盖，低优先级只补空值 |
| 去重 | 同 ID 节点按 `last_seen` 取新；地址/标签取并集 |

### 3.6 缓存、去重与新鲜度

- `collector` 每个源维护 `lastGood model.Snapshot` 与 `lastHash`；另维护合并后的
  `merged` 快照与 `mergedHash`。
- 内容哈希 = 对“去掉 `GeneratedAt` 后的规范化 JSON”做 SHA-256；源哈希不变表示该源
  无变化，合并哈希不变则不写 `snapshots`。
- 新鲜度阈值：

| 数据 | fresh | stale（黄色） | offline（灰色） |
| --- | --- | --- | --- |
| 拓扑/服务 | ≤ 30 s | 30 s–2 min | > 2 min |
| 流量 | ≤ 2×采集间隔 | 2×–5× | > 5× |
| 巡检 | ≤ 2×采集间隔 | 2×–10× | > 10× |

- 页面永远返回 200 + 数据 + `stale`；只有“从未成功采集过”才返回 503 与空态页。
- API 的 ETag 基于未压缩响应体（见 §7.2）；`If-None-Match` 命中返回 304，减少移动端流量。

### 3.7 失败语义

| 情况 | 行为 | 用户可见 |
| --- | --- | --- |
| 单条记录字段非法 | 丢弃该记录，追加 warning | 顶部“部分数据缺失” |
| 单个源失败 | 用 last-good，标 stale | 数据源徽标变黄/灰 |
| 全部源失败且无 last-good | 503 空态页 | “尚未采集到数据”+重试按钮 |
| SQLite 写失败 | 保留内存 last-good，日志 error | 顶部“存储异常，展示实时快照” |
| 迁移失败 | 启动失败，退出码 3 | stderr 明确版本与路径 |

---

## 4. 存储（SQLite）

### 4.1 驱动与 PRAGMA 裁决

- **D-05：使用 `modernc.org/sqlite`（纯 Go，无 cgo）**。理由：Windows/amd64 与
  android/arm64 的 `CGO_ENABLED=0` 构建不能依赖系统 libsqlite3；`mattn/go-sqlite3`
  需要 cgo，直接排除。代价是二进制增大，可接受。
- 备选：`github.com/ncruces/go-sqlite3`（wazero）。若 modernc 在 android/arm64
  出现运行问题，W-10 可在不改 schema 的前提下切换，接口不变。
- 启动 PRAGMA：

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;
PRAGMA temp_store = MEMORY;
```

### 4.2 Schema（v1）

```sql
CREATE TABLE IF NOT EXISTS schema_meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
-- 初始写入 ('schema_version','1')

CREATE TABLE IF NOT EXISTS snapshots (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  sources_json   TEXT    NOT NULL DEFAULT '[]', -- 参与合并的源，按优先级
  schema_version INTEGER NOT NULL,
  generated_at   INTEGER NOT NULL,   -- UTC 毫秒
  ingested_at    INTEGER NOT NULL,
  content_hash   TEXT    NOT NULL,   -- 合并快照的哈希
  stale          INTEGER NOT NULL DEFAULT 0,
  raw_gzip       BLOB                -- 可选，仅保留最近 N 条，便于排障
);
CREATE INDEX IF NOT EXISTS idx_snapshots_time
  ON snapshots(generated_at DESC);

CREATE TABLE IF NOT EXISTS nodes (
  id             TEXT PRIMARY KEY,
  name           TEXT NOT NULL,
  kind           TEXT NOT NULL,
  tier           INTEGER NOT NULL DEFAULT 3,
  status         TEXT NOT NULL,
  platform       TEXT NOT NULL DEFAULT '',
  addresses_json TEXT NOT NULL DEFAULT '[]',
  labels_json    TEXT NOT NULL DEFAULT '{}',
  first_seen     INTEGER NOT NULL,
  last_seen      INTEGER NOT NULL,
  source         TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_nodes_status ON nodes(status);
CREATE INDEX IF NOT EXISTS idx_nodes_tier   ON nodes(tier);

CREATE TABLE IF NOT EXISTS services (
  id         TEXT PRIMARY KEY,
  node_id    TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  protocol   TEXT NOT NULL,
  port       INTEGER NOT NULL,
  status     TEXT NOT NULL,
  version    TEXT NOT NULL DEFAULT '',
  last_seen  INTEGER NOT NULL,
  source     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_services_node   ON services(node_id);
CREATE INDEX IF NOT EXISTS idx_services_status ON services(status);

CREATE TABLE IF NOT EXISTS links (
  id         TEXT PRIMARY KEY,
  src        TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  dst        TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,
  status     TEXT NOT NULL,
  weight     INTEGER NOT NULL DEFAULT 1,
  last_seen  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_links_src ON links(src);
CREATE INDEX IF NOT EXISTS idx_links_dst ON links(dst);

CREATE TABLE IF NOT EXISTS flow_samples (
  node_id    TEXT    NOT NULL,
  iface      TEXT    NOT NULL,
  ts         INTEGER NOT NULL,
  rx_bps     INTEGER NOT NULL,
  tx_bps     INTEGER NOT NULL,
  latency_ms REAL,
  loss_pct   REAL,
  source     TEXT    NOT NULL,
  PRIMARY KEY (node_id, iface, ts)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_flow_ts ON flow_samples(ts);

CREATE TABLE IF NOT EXISTS flow_rollups (
  bucket         INTEGER NOT NULL,   -- 对齐到 bucket_seconds
  bucket_seconds INTEGER NOT NULL,   -- 60 或 300
  node_id        TEXT    NOT NULL,
  iface          TEXT    NOT NULL,
  avg_rx_bps INTEGER NOT NULL,
  max_rx_bps INTEGER NOT NULL,
  avg_tx_bps INTEGER NOT NULL,
  max_tx_bps INTEGER NOT NULL,
  avg_lat_ms REAL,
  max_loss   REAL,
  PRIMARY KEY (bucket_seconds, bucket, node_id, iface)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS check_runs (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  target_id  TEXT    NOT NULL,
  kind       TEXT    NOT NULL,
  status     TEXT    NOT NULL,
  ts         INTEGER NOT NULL,
  latency_ms REAL,
  message    TEXT NOT NULL DEFAULT '',
  source     TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_check_target_time ON check_runs(target_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_check_time        ON check_runs(ts);

CREATE TABLE IF NOT EXISTS check_state (
  target_id  TEXT PRIMARY KEY,
  kind       TEXT    NOT NULL,
  status     TEXT    NOT NULL,
  latency_ms REAL,
  last_run   INTEGER NOT NULL,
  fail_streak INTEGER NOT NULL DEFAULT 0,
  pass_streak INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS events (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  ts        INTEGER NOT NULL,
  severity  TEXT    NOT NULL,   -- info|warn|error
  source    TEXT    NOT NULL,
  node_id   TEXT,
  title     TEXT    NOT NULL,
  detail    TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_events_time ON events(ts DESC);

CREATE TABLE IF NOT EXISTS source_state (
  source        TEXT PRIMARY KEY,
  last_ok_at    INTEGER,
  last_error    TEXT NOT NULL DEFAULT '',
  last_error_at INTEGER,
  last_hash     TEXT NOT NULL DEFAULT '',
  last_version  TEXT NOT NULL DEFAULT ''
);
```

### 4.3 写入路径

- 一个快照一个事务；`BEGIN IMMEDIATE` 避免 WAL 写竞争。
- 写入的是**合并后的快照**：`snapshots.sources_json` 记录参与的源，记录级
  `source` 记录该字段的胜出来源。
- **写序固定为 `nodes → services → links → flows → checks → events`**；`services`/`links`
  引用未知节点时丢弃该行并追加 warning，避免外键失败导致整批回滚。
- `nodes/services/links` 采用 upsert；本次快照未出现的节点不立即删除，超过
  `last_seen > 24h` 才清理（保留历史可见性）。
- `flow_samples` 用 `INSERT OR REPLACE`，同一 `(node,iface,ts)` 幂等。
- `check_state` 在插入 `check_runs` 后按 `status` 更新 `fail_streak/pass_streak`。
- 原始 `raw_gzip` 只保留每个源最近 20 条，超出按时间删除。

### 4.4 汇总与保留

| 数据 | 保留 | 汇总 |
| --- | --- | --- |
| `flow_samples` | 24 h | 每 1 min 汇总进 `flow_rollups`（avg/max） |
| `flow_rollups` | 7 d（1 min 桶） | 每 5 min 再汇总为 5 min 桶，保留 90 d |
| `check_runs` | 30 d | `check_state` 保留最新状态 |
| `snapshots` | 7 d | 仅保留变化点 |
| `events` | 30 d | — |

- 汇总任务每 5 min 跑一次，单事务、限量（每次 ≤ 5000 行），避免长事务。
- 每天 03:17 UTC 执行保留清理；每周 `PRAGMA wal_checkpoint(TRUNCATE)`。
- 删除按时间索引分批 `DELETE ... LIMIT 10000`，循环直到完成。

### 4.5 迁移

- `schema_meta.schema_version` 单调递增；迁移函数列表 `[]func(*sql.Tx) error`。
- 启动时在事务内逐版本执行；失败回滚并退出码 3。
- 只做加法迁移（加表/加列/加索引）；破坏性变更必须新表 + 拷贝 + 改名，并在
  发布说明中标注。
- `--db` 默认 `./nexus-ui.db`；`:memory:` 仅测试使用。

---

## 5. 拓扑视图

### 5.1 建图

输入：`nodes`、`services`、`links`、`check_state`。

1. 节点集合 = `nodes`；孤立节点也保留，放入其 tier 行。
2. 服务不单独成点，作为节点徽标（数量 + 异常数）；服务异常把节点状态提升为 `degraded`。
3. 链路来源优先级：显式 `links` > 服务监听同节点推断 > floweye 观测到的对端 >
   tracekit 事件中的调用关系（仅补足，不覆盖）。
4. 去重：无向重复边合并，方向保留；自环丢弃并计数。
5. 没有边的图按 tier 分列展示，不强行连线。

### 5.2 稳定 ID 与确定性

- 节点/服务/链路 ID 只由名称/协议/端口/kind 派生，不含时间、随机数、自增 ID。
- 同层排序键：`(statusRank, tier, name, id)`；`statusRank`：offline 0、degraded 1、
  unknown 2、online 3（异常优先露出）。
- 布局不读取 map 迭代顺序；所有遍历先排序。
- 输出 SVG 前对属性排序；同一快照 + 同一视口参数必须逐字节一致。

### 5.3 分层布局算法

不引入力导向（随机、不可测、移动端抖动）。采用**分层 + 重心排序**：

```
tier(n) = n.Tier，缺省按 kind 推断：
  router/edge/gateway → 0
  relay/core          → 1
  server/vps/service  → 2
  phone/device/client → 3

rows = groupBy(nodes, tier)
for each row: sort by (statusRank, name, id)

for iter in 1..4:                  // 重心法，固定 4 轮
  for each row (从上到下、再从下到上):
    for each node in row:
      nbrX = 相邻 tier 中已连接节点的平均列号
      if 有邻居: n.key = nbrX else n.key = 当前列号
    stableSort(row, by n.key, name, id)  // 平局用 name,id，保证确定性

坐标：x = margin + col*colGap；y = margin + tier*tierGap
边：直线 + 轻微三次贝塞尔；同列相邻节点不重叠
```

参数（桌面 / 移动）：

| 参数 | 桌面 | 移动 |
| --- | --- | --- |
| 节点宽高 | 160×48 | 132×40 |
| 横向间距 | 64 | 40 |
| 纵向间距 | 96 | 72 |
| 视口 | 1200×800 | 390×844 |
| 最大可见节点 | 300 | 80（超出聚类） |

### 5.4 渲染与交互

- **D-07：服务端生成 SVG**。`topology.SVG(g, opt) ([]byte, error)` 输出完整
  `<svg viewBox>`，包含 `<title>`、`aria-label`、`role="img"`；节点带
  `data-node-id`，边带 `data-link-id`。
- 页面首屏直接内联 SVG，无 JS 也能看；`topology.js` 只做：
  - 指针拖拽平移（修改 `viewBox`）、双指缩放、滚轮缩放（带限幅）；
  - 点击/回车选中节点，侧栏显示详情（详情 HTML 由服务端片段接口返回）；
  - 高亮邻居、按状态/类型过滤（纯 CSS class 切换）；
  - 记住缩放/位置到 `sessionStorage`，不写服务器。
- 深链：`/#node=<id>` 或 `/topology?focus=<id>`；刷新后恢复选中。
- 不做客户端重新布局；窗口尺寸变化只调整 `viewBox` 与换行，不改变拓扑坐标。

### 5.5 规模降级与聚类

- 节点数 > 300（移动端 > 80）：按 `Labels["group"]` 或名称前缀聚类，显示
  聚合节点（数量、异常数）；点击聚类展开该组。
- 边数 > 2000：只画“异常边 + 选中节点邻边 + 采样后的正常边”，其余计数展示。
- 聚类同样使用稳定 ID `cluster:<group>` 与确定性排序。
- 提供“只看异常”开关，默认在存在 offline/degraded 时高亮但不隐藏。

### 5.6 视觉编码

| 状态 | 形状 | 颜色 | 文本 |
| --- | --- | --- | --- |
| online | 圆形 | 绿 `#1a7f37` | 在线 |
| degraded | 菱形 | 琥珀 `#9a6700` | 降级 |
| offline | 方形 | 红 `#cf222e` | 离线 |
| unknown | 虚线圆 | 灰 `#57606a` | 未知 |

- 颜色不是唯一信息通道：形状 + 文本 + `aria-label` 同时表达。
- 对比度 ≥ 4.5:1；不依赖 hover；焦点环 2 px。
- 边：正常灰色实线，异常红色虚线，观测流量边按权重加粗。

### 5.7 空态与错误态

- 无数据：显示“尚未采集到拓扑”，附最后尝试时间与错误摘要（脱敏）。
- 全部 stale：顶部黄色横幅“数据可能过期”，SVG 仍然可交互。
- 单节点详情缺失：侧栏显示“该节点暂无服务/巡检数据”，不报错。

---

## 6. 面板

### 6.1 流量面板

数据：`flow_samples` / `flow_rollups`；窗口 `5m|15m|1h|6h`，桶大小
`10s|1m|5m` 自动选择。

- 顶部摘要：总入口/出口带宽（当前/峰值）、平均时延、最大丢包、异常接口数。
- 每节点一行：名称、状态、迷你曲线（服务端 SVG sparkline）、当前/峰值、时延/丢包。
- 阈值（可在配置中覆盖，默认）：
  - 丢包 > 2% → 黄；> 10% → 红；
  - 时延 > 100 ms → 黄；> 300 ms → 红；
  - 带宽 > 链路容量 80% → 黄（容量未知则不判）。
- 聚合在 SQL 中完成（`GROUP BY bucket`），Go 只做序列补齐与格式化。
- 空序列补 0 还是断点：**断点**（`null`），避免把“没数据”误读为“零流量”。
- 单位为 bit/s，展示自动换算 Kbps/Mbps/Gbps；保留 1 位小数。

### 6.2 巡检面板

数据：`check_state` + `check_runs`。

- 顶部：通过率（24h）、失败目标数、连续失败最长、最近一次巡检时间。
- 目标列表：名称、类型、状态、最近时延、24h 通过率、连续失败次数、最后错误摘要。
- 时间条：最近 24h 按 5 min 桶的通过/失败色块（服务端 SVG，键盘可聚焦摘要）。
- 失败优先排序；`fail_streak >= 2` 标红并置顶。
- 目标可以是节点或服务；服务巡检失败同时把所属节点标为 degraded。

### 6.3 新鲜度与状态徽标

- 页面右上角统一徽标：`实时` / `X 秒前` / `数据过期` / `离线快照`。
- 每个数据源一个小圆点：绿（fresh）、黄（stale）、灰（offline/未配置）。
- 时间显示用 `<time datetime="RFC3339">`，JS 转本地时区；无 JS 时显示 UTC。

### 6.4 组件清单（手写，无框架）

| 组件 | 实现 | 说明 |
| --- | --- | --- |
| 状态点/徽标 | CSS + HTML | 颜色/形状/文本三重编码 |
| Sparkline | 服务端 SVG `polyline` | 固定 viewBox，无 JS |
| 时间条 | 服务端 SVG `rect` 网格 | 每格 `<title>` 提示 |
| 表格 | `<table>` + CSS | 移动端变卡片（`data-label`） |
| 筛选 | `<form method="get">` | 无 JS 可用；JS 做即时过滤 |
| 详情侧栏 | 服务端片段 + `fetch` | 失败时回退整页链接 |
| 提示条 | HTML + CSS | 不自动消失，避免错过 |

### 6.5 面板 JSON

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-13T06:00:00Z",
  "stale": false,
  "window": "15m",
  "bucket_seconds": 10,
  "data": {
    "summary": {"rx_bps": 0, "tx_bps": 0, "peak_rx_bps": 0, "avg_latency_ms": 0, "max_loss_pct": 0},
    "series": [
      {"node_id": "node:edge-1", "iface": "eth0", "points": [[1765600000000, 1000, 2000, 12.5, 0.1]]}
    ]
  },
  "warnings": []
}
```

`points` 每项为 `[ts_ms, rx_bps, tx_bps, latency_ms, loss_pct]`，缺失值为 `null`。

---

## 7. HTTP 接口与页面

### 7.1 路由

| 方法 | 路径 | 用途 | 缓存 | 鉴权 |
| --- | --- | --- | --- | --- |
| GET | `/` | 总览（摘要 + 拓扑缩略 + 面板摘要） | ETag | 可选 |
| GET | `/topology` | 完整拓扑页 | ETag | 可选 |
| GET | `/panels/traffic` | 流量面板页 | ETag | 可选 |
| GET | `/panels/checks` | 巡检面板页 | ETag | 可选 |
| GET | `/nodes/{id}` | 节点详情片段/整页 | ETag | 可选 |
| GET | `/api/v1/snapshot` | 统一快照（默认不含 flows/checks 序列，`?include=all` 才带） | ETag | 可选 |
| GET | `/api/v1/topology` | 拓扑图数据 | ETag | 可选 |
| GET | `/api/v1/traffic?window=15m` | 流量序列 | ETag | 可选 |
| GET | `/api/v1/checks?window=24h` | 巡检状态 | ETag | 可选 |
| GET | `/api/v1/events?limit=50` | 最近事件 | ETag | 可选 |
| GET | `/api/v1/meta` | 版本、源状态、schema 版本 | no-store | 否 |
| GET | `/healthz` | 存活/最近采集 | no-store | 否 |
| GET | `/metrics` | 可选 Prometheus 文本 | no-store | 可选 |
| GET | `/auth?token=...` | 设置只读会话 cookie 后 302 | no-store | 否 |
| GET | `/manifest.webmanifest` | PWA 清单 | max-age=300 | 否 |
| GET | `/sw.js` | Service Worker | no-cache | 否 |
| GET | `/assets/*` | 静态资源（模板自动加 `?v=<version>`） | 带版本 `max-age=31536000, immutable`；无版本 `max-age=300` | 否 |
| GET | `/offline.html` | 离线兜底页 | max-age=86400 | 否 |
| 其他 | 任意 | `405`（写方法）/`404` | — | — |

**只读硬约束**：路由表没有 POST/PUT/PATCH/DELETE；`/auth` 只接受 GET 且只写
cookie，不修改任何配置。测试必须断言 `POST /api/v1/topology` 返回 405。

### 7.2 响应约定

- JSON 顶层统一：`schema_version`、`generated_at`、`stale`、`data`、`warnings`。
- 错误：`{"error":{"code":"not_found","message":"..."}}`，不返回堆栈。
- 压缩：标准库 `compress/gzip`，仅对 JSON/HTML/SVG 且 > 1 KiB 启用。
- ETag：对**未压缩**的响应体做 `sha256(body)`，取前 32 位十六进制；压缩不影响
  ETag，响应加 `Vary: Accept-Encoding`。`If-None-Match` 命中 304 且无 body。
- 安全头：
  - `Content-Security-Policy: default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`
  - `X-Content-Type-Options: nosniff`
  - `Referrer-Policy: no-referrer`
  - `Permissions-Policy: geolocation=(), camera=(), microphone=()`
  - TLS 启用时加 `Strict-Transport-Security: max-age=31536000`
- 不允许内联脚本/样式；模板中的动态值走 `html/template` 转义。服务端 SVG 用
  呈现属性（`fill=`）或外部 CSS class，不写 `style=` 属性，避免被 CSP 拦截。

### 7.3 鉴权

- 默认只监听 `127.0.0.1`，不需要令牌。
- `--host 0.0.0.0` 或任意非回环地址时：
  - 若提供 `--auth-token`（或 `NEXUS_UI_TOKEN`），启用只读鉴权；
  - 否则拒绝启动，除非显式 `--allow-anonymous`（日志高亮警告）。
- 浏览器流程：访问 `/auth?token=<urlencoded>` → 常量时间比较 → 设置
  `HttpOnly; SameSite=Lax; Path=/` cookie（TLS 时 `Secure`）→ 302 到 `/`。
- API 也接受 `Authorization: Bearer <token>`，方便脚本。
- 登录失败不区分“令牌错/缺失”，统一 401；失败计数按 IP 简单限速（10 次/分钟）。
- 令牌在 URL 中只出现一次：访问日志必须去掉 query string；页面加
  `Referrer-Policy: no-referrer`，避免令牌经外链泄漏。
- `/auth` 成功后返回 `Clear-Site-Data: "cache"`，清掉上一位使用者留下的 API 缓存；
  会话 cookie `Max-Age=30d`，无“登出”写接口（清 cookie 即可）。
- `/healthz` 与静态资源不需要鉴权；`/api/v1/meta` 不泄露令牌与路径。

### 7.4 静态导出（W-14 双通道之一）

`nexus-ui export --db <path> --out <dir>`：

- 输出 `index.html`、`topology/index.html`、`panels/*.html`、`assets/*`、
  `snapshot.json`、`manifest.webmanifest`、`sw.js`。
- 页面内嵌当前快照，轮询脚本检测到 `file://` 或静态托管时禁用实时刷新，只显示
  “快照时间”；提供“下载 JSON”链接。
- 适合发布到锚点 page-dir；纯静态托管下 Service Worker 是否可用取决于 HTTPS。
- 发布双通道：二进制内置服务用于实时视图；`export` 产物交给
  `nexus publish --dir <out>`（或等价 page-dir 上传）做锚点发布。具体参数以
  nexus CLI 为准，W-14 封装成 `scripts/publish-static.sh` 并写进 `docs/PLATFORMS.md`。
- 导出物不含令牌、数据库路径、内部错误堆栈。

---

## 8. 移动端与 PWA

### 8.1 响应式布局

| 断点 | 布局 |
| --- | --- |
| < 640 px | 单列：状态摘要 → 拓扑（可折叠，默认展开首屏）→ 流量 → 巡检；表格变卡片 |
| 640–1023 px | 两列：拓扑占满宽，面板并排 |
| ≥ 1024 px | 左侧导航 + 主内容 + 右侧详情栏 |

- 触控目标 ≥ 44×44 px；间距 ≥ 8 px。
- 拓扑支持单指拖拽、双指缩放；不与页面滚动冲突（`touch-action: none` 仅作用在 SVG）。
- 详情用底部抽屉而非 hover；关闭按钮 44 px。
- 适配 `env(safe-area-inset-*)`；`prefers-reduced-motion` 时关闭过渡。
- 字号最小 14 px，正文 16 px；深色模式用 `prefers-color-scheme`，不引入切换器。

### 8.2 Manifest

```json
{
  "name": "Nexus 全网总控台",
  "short_name": "Nexus",
  "lang": "zh-CN",
  "start_url": "/",
  "scope": "/",
  "display": "standalone",
  "background_color": "#ffffff",
  "theme_color": "#0b3d2e",
  "icons": [
    {"src": "/assets/icons/icon-192.png", "sizes": "192x192", "type": "image/png"},
    {"src": "/assets/icons/icon-512.png", "sizes": "512x512", "type": "image/png"},
    {"src": "/assets/icons/maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"}
  ]
}
```

### 8.3 Service Worker 策略

| 请求 | 策略 | 回退 |
| --- | --- | --- |
| 导航（`mode=navigate`） | network-first，3 s 超时 | 缓存页面 → `/offline.html` |
| `/api/v1/*` | network-first | 最近一次成功响应（Cache Storage），加 `X-Nexus-Offline: 1` |
| `/assets/*` | cache-first | 网络 |
| `/healthz`、`/auth`、`/sw.js` | 不缓存 | 网络 |
| `/manifest.webmanifest` | stale-while-revalidate | 缓存 |

- 缓存名 `nexus-shell-v<版本>` 与 `nexus-api-v1`；激活时清理旧版本。
- 只预缓存静态资源与 `/offline.html`，**不预缓存 `/` 与面板页**：开鉴权时页面
  需要登录，预缓存会拿到 401。页面导航由 network-first 在运行时写入缓存。
- 只缓存 GET；不缓存带 `Authorization` 的请求，也不缓存 `/healthz`、`/auth`。
- 离线时页面顶部显示“离线快照 · 数据时间 …”，并禁用“刷新”按钮的自动轮询。
- `sw.js` 由 `go:embed` 提供，服务时注入构建版本（`const VERSION = "..."`），
  `Cache-Control: no-cache`，保证升级能拿到新缓存名。

### 8.4 安全上下文（D3 的关键约束）

- Service Worker、安装提示、部分缓存能力要求 **HTTPS 或 localhost**。
- `http://<node>.internal:8080` 不是安全上下文：页面能看，但**不能离线缓存、
  不能“添加到主屏幕”**。设计上必须优雅降级：
  - `window.isSecureContext === false` 时不注册 SW；
  - 页面显示一次性提示“当前为 HTTP，离线能力不可用；配置 TLS 后可安装”；
  - manifest 仍提供，但不主动弹安装提示。
- 推荐部署：certwarden 为 `<node>.internal` 签发证书，`nexus-ui serve
  --tls-cert cert.pem --tls-key key.pem`。证书信任链按 certwarden 的说明安装到
  手机/PC。
- 不推荐让用户改 `chrome://flags` 绕过安全上下文；文档只作为排障备注。

### 8.5 Android 与 `.internal` 直访

- Android 上用 Chrome 打开 `https://<node>.internal:<port>`；同一 Wi-Fi/VPN 下
  `.internal` 由 nexus 解析。
- “添加到主屏幕”后以 standalone 打开；返回键走浏览器历史，不拦截。
- Termux 运行同一 linux/arm64 二进制；Android WebView 仅作为可选壳，MVP 不开发。
- 端口建议 ≥ 1024（如 8080/8443）；不要用默认令牌，不要把端口直接暴露公网。
- Windows 首次监听非回环地址需放行防火墙入站端口；文档在 `docs/PLATFORMS.md` 给出命令。

### 8.6 性能预算（移动端）

| 资源 | 预算 |
| --- | --- |
| HTML（gzip） | < 40 KiB |
| CSS | < 12 KiB |
| JS（首屏） | < 20 KiB |
| SVG（200 节点） | < 120 KiB |
| 图标 | 192/512 各一，PNG < 30 KiB |
| 首屏请求数 | ≤ 6 |

- 首屏不加载 htmx；只有详情片段交互需要时再按需 `import()` 或直接 `fetch` 手写。
- 图片只有图标；不引入字体文件，使用系统字体栈。

---

## 9. 关键裁决汇总

| 编号 | 裁决 | 理由 |
| --- | --- | --- |
| D-01 | Go 标准库 HTTP + `html/template` + `embed` | 满足 D1，无构建链，交叉编译简单 |
| D-02 | 前端 vanilla JS + 手写 CSS；htmx 可选且 vendored | 避免 Node；htmx 不承担高频刷新 |
| D-03 | 服务端生成 SVG（拓扑、sparkline、时间条） | 确定性、可 golden、低端手机友好 |
| D-04 | 轮询 + ETag，不用 WebSocket/SSE | 5–10 s 新鲜度足够；实现与代理友好 |
| D-05 | SQLite 纯 Go 驱动 `modernc.org/sqlite` | `CGO_ENABLED=0` 跨平台；避免 libsqlite3 |
| D-06 | 只读命令白名单 + 仅 GET 路由 | 把 D2 变成代码与测试约束 |
| D-07 | 分层 + 重心布局，固定 4 轮 | 稳定、可测、无随机抖动 |
| D-08 | 稳定 ID 不含时间/随机数/自增 | 快照去重、深链、增量更新 |
| D-09 | 失败保留 last-good + `stale` | 页面可用性优先；5xx 只用于无数据/启动失败 |
| D-10 | 时间 UTC 毫秒存储，RFC3339 传输 | 跨时区/跨平台一致 |
| D-11 | 单令牌只读鉴权；非回环默认强制 | 手机直访可用且不裸奔 |
| D-12 | PWA 在 HTTP `.internal` 下降级 | 遵守浏览器安全上下文，不假装可离线 |
| D-13 | `nexus-ui export` 静态快照 | 覆盖 W-14 锚点发布；无后端也能看 |
| D-14 | 外部资源零依赖 | 内网/离线可用，无供应链与隐私风险 |

---

## 10. 测试策略

### 10.1 测试金字塔

| 层 | 范围 | 工具 | 门槛 |
| --- | --- | --- | --- |
| 单元 | model/ids/normalize、布局、聚合、保留 | `go test` | `internal/{model,topology,panel}` 覆盖率 ≥ 75% |
| 契约 | nexus/floweye/tracekit JSON fixture → 统一模型 | `go test` + `tests/contract/testdata` | 每个源至少 5 个 fixture（正常/缺字段/脏值/超大/空） |
| 集成 | source→store→web 全链路 | `httptest` + 临时 SQLite | 关键路由状态码/JSON 形状/405/304 |
| 渲染 | SVG golden、HTML 无 JS 可读 | `go test` golden | 同一输入逐字节一致 |
| 端到端 | 桌面/移动/离线/PWA | Playwright（Chromium + Pixel 7 模拟） | 关键路径全绿；无 serious axe |
| 性能 | 200 节点/1000 边布局、API、首屏 | `go test -bench`、Lighthouse/Playwright | 达 §1.3 指标 |
| 安全 | 只读、命令白名单、CSP、令牌 | 单元 + e2e | `POST` 405；无内联脚本；令牌不进日志 |

### 10.2 必测用例（摘）

1. `nexus ls` 缺 `addresses`：节点仍出现，warning 计数 +1。
2. `status` 返回未知枚举 `"sleeping"`：映射 `unknown`，不 panic。
3. 同一快照重复采集：`snapshots` 不新增，`last_ok_at` 更新。
4. 源全部失败：保留旧拓扑，页面 200 且 `stale=true`。
5. 从未成功：`/` 返回 503 空态；`/healthz` 返回 503。
6. `POST /api/v1/topology` → 405；`DELETE /nodes/x` → 405。
7. `If-None-Match` 二次请求 → 304。
8. 非回环 + 无令牌启动 → 退出码 2，stderr 明确提示。
9. 布局输入乱序 → 输出与排序后的稳定输入一致。
10. 300+ 节点 → 聚类生效，SVG 节点数 < 阈值。
11. 移动端 390×844：拓扑可拖拽/缩放，表格变卡片，无横向滚动。
12. 离线：SW 返回缓存页面，顶部显示“离线快照”。
13. HTTP 非 localhost：不注册 SW，显示降级提示。
14. `export` 产物不含令牌/绝对路径，`index.html` 可直接打开。
15. Windows 路径/换行：`--db C:\tmp\x.db`、配置文件 CRLF 均可解析。

### 10.3 fixture 约定

```
tests/contract/testdata/
  nexus/ls_basic.json
  nexus/ls_missing_fields.json
  nexus/service_basic.json
  nexus/status_basic.json
  floweye/flow_basic.json
  tracekit/events_basic.ndjson
  golden/topology_200.svg
```

- fixture 必须来自真实命令输出（脱敏），不允许手编“理想 JSON”作为唯一依据。
- 每个 fixture 配期望的统一模型 JSON；契约测试做深度比较（时间归一化后）。
- 真实 nexus JSON 到位后，先加 fixture 再改映射，PR 标题带 W-10。

### 10.4 CI 矩阵

`.github/workflows/ci.yml`：

| Job | Runner | 内容 |
| --- | --- | --- |
| `lint-test` | `ubuntu-latest` | `gofmt -l`、`go vet ./...`、`go test -race ./...`、契约与 golden |
| `windows-amd64` | `windows-latest` | `go build ./...`、`go test ./...`（跳过仅 POSIX 的进程组用例） |
| `android-arm64` | `ubuntu-latest` + QEMU + `termux/termux-docker:aarch64` | 构建 `GOOS=linux GOARCH=arm64 CGO_ENABLED=0`，在 Termux 容器跑单元/集成与 `serve` smoke |
| `android-build` | `ubuntu-latest` | `GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/nexus-ui`，产出 artifact（已验证该组合可构建） |
| `e2e` | `ubuntu-latest` | Playwright：桌面 + Pixel 7 + 离线 + 405/304 + 无 JS 首屏 |
| `release` | `ubuntu-latest` | `CGO_ENABLED=0` 构建 linux/amd64、linux/arm64、windows/amd64、android/arm64；生成 `SHA256SUMS` |

说明：

- 纯 Go 驱动意味着所有平台 `CGO_ENABLED=0`；CI 显式设置，防止隐式 cgo。
- `GOOS=android` 产物是 Android 可执行文件，**不在 Termux（Linux ABI）里直接跑**；
  Termux job 跑 `linux/arm64` 产物，二者都保留，避免“构建过但没跑过”的盲区。
- 真实 Android WebView/PWA 安装属 W-15 手工/模拟器验收；CI 用 Pixel 7 视口覆盖
  布局与交互，用 HTTPS 本地证书覆盖 SW。
- Windows job 跑核心测试；进程组/信号相关用例用 `runtime.GOOS` 跳过并在
  `docs/PLATFORMS.md` 标注。

本地等价命令：

```bash
test -z "$(gofmt -l .)" && go vet ./... && go test -race ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./cmd/nexus-ui
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build ./cmd/nexus-ui
CGO_ENABLED=0 GOOS=linux  GOARCH=arm64 go build ./cmd/nexus-ui
```

### 10.5 发布门禁

- 上述 CI 全绿；`go test -race` 无 flaky（连续 3 次）。
- `docs/DESIGN.md` 与实现不一致时，PR 必须同步更新。
- 发布说明包含：版本、schema 版本、保留策略变更、兼容性、已知限制（HTTP 无 SW）。
- 二进制 `--version` 输出版本、commit、Go 版本、schema 版本。

---

## 11. 交付映射

| 工作项 | 依赖本文 | 交付物 | 完成定义 |
| --- | --- | --- | --- |
| W-02 骨架 | §2、§7、§10.4 | 目录、`cmd`、config、embed、`/healthz`、空态页、CI | `go build/test` 三平台过；页面可打开 |
| W-10 适配层 | §3、§4 | source 三适配器、SQLite、collector、契约测试 | 真实/fixture 数据入库；失败降级可演示 |
| W-11 拓扑 | §5 | 建图、布局、SVG、聚类、交互 | 200 节点 golden 稳定；移动端可拖拽 |
| W-12 面板 | §6、§7 | 流量/巡检视图、API、ETag | 窗口切换正确；空序列断点；405/304 测试过 |
| W-13 移动/PWA | §8 | 响应式、manifest、SW、TLS 降级 | Pixel 7 无横向滚动；HTTPS 可离线；HTTP 提示正确 |
| W-14 发布 | §7.4 | `export`、发布脚本、双通道 | 静态产物可离线打开；二进制可下载 |
| W-15 e2e | §10 | Playwright 全套、性能与 a11y | 关键路径全绿；指标达标 |

### 11.1 接口冻结点

- W-10 结束前冻结 `model.Snapshot` 与 `/api/v1/*` 的 JSON 形状；之后只允许加字段。
- W-11 结束前冻结 SVG 的 `data-*` 属性与 `/#node=<id>` 深链。
- W-13 结束前冻结 `sw.js` 缓存名与 manifest 字段。

---

## 12. 风险与开放问题

| 编号 | 问题 | 影响 | 建议 | 裁决人/期限 |
| --- | --- | --- | --- | --- |
| P-01 | nexus CLI JSON 真实字段/版本未固化 | 适配层可能返工 | W-10 第一天采集真实输出做 fixture；解析层隔离 | 协调者，W-10 启动前 |
| P-02 | floweye 仓库当前仅 seed，查询 API 未实现 | 流量面板无真实数据 | 先 fixture/replay；接口按 `Source` 抽象，后续替换 | 协调者，W-12 前 |
| P-03 | `modernc.org/sqlite` 属较大依赖，是否违反“依赖最小化” | 构建体积/审批 | 仅此一个第三方依赖；若否决，改用经批准的纯 Go SQLite 驱动（如 ncruces），schema 与接口不变 | 协调者，W-02 前 |
| P-04 | 纯 HTTP `.internal` 无法安装 PWA | D3 体验不完整 | 提供 TLS；无 TLS 明确降级；不伪造能力 | 已裁决（D-12） |
| P-05 | Android 真机 WebView 自动化成本高 | 回归覆盖不足 | CI 用 Termux arm64 + Pixel 视口；真机 W-15 手工清单 | W-15 |
| P-06 | 200 节点以上 SVG 体积/交互性能 | 移动端卡顿 | 聚类阈值 + 只画异常/邻边；实测后调参 | W-11 |
| P-07 | 共享令牌的轮换与泄露 | 内网数据暴露 | 令牌启动时读取、重启生效；文档给出轮换与撤销步骤 | W-13 |
| P-08 | 保留策略导致历史对比缺失 | 排障时间窗不足 | 默认 24h 原始/90d 5m 汇总；按需调大并评估磁盘 | W-10 |
| P-09 | Windows 进程组终止语义 | 采集超时可能留子进程 | W-10 用 Job Object；无则 `Process.Kill` + 文档标注 | W-10 |
| P-10 | 静态导出与实时页面代码分叉 | 维护成本 | 同一模板 + `Mode` 标志；e2e 同时覆盖两种模式 | W-14 |

---

## 附录 A：统一模型 JSON 示例

### A.1 nexus `ls`（目标形状，待 P-01 校准）

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-13T06:00:00Z",
  "nodes": [
    {
      "name": "edge-1.internal",
      "kind": "router",
      "status": "online",
      "platform": "linux/amd64",
      "addresses": [
        {"family": "ipv4", "addr": "10.0.0.1", "scope": "private"},
        {"family": "ipv6", "addr": "fd00::1", "scope": "private"}
      ],
      "labels": {"group": "edge", "region": "cn-east"},
      "last_seen": "2026-12-13T05:59:58Z"
    }
  ]
}
```

### A.2 nexus `service ls`

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-13T06:00:00Z",
  "services": [
    {
      "node": "edge-1.internal",
      "name": "certwarden",
      "protocol": "https",
      "port": 8443,
      "status": "online",
      "version": "1.4.0",
      "last_seen": "2026-12-13T05:59:57Z"
    }
  ]
}
```

### A.3 floweye 查询响应（目标形状）

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-13T06:00:00Z",
  "samples": [
    {
      "node": "edge-1.internal",
      "iface": "eth0",
      "ts": "2026-12-13T05:59:50Z",
      "rx_bps": 125000000,
      "tx_bps": 43000000,
      "latency_ms": 12.4,
      "loss_pct": 0.02
    }
  ]
}
```

### A.4 tracekit 事件（NDJSON，逐行）

```json
{"ts":"2026-12-13T05:59:40Z","level":"warn","event":"http.request.done","node":"edge-1.internal","fields":{"status":502,"dur_ms":1830}}
```

---

## 附录 B：术语

| 术语 | 含义 |
| --- | --- |
| 快照 | 一次采集得到的统一模型 |
| last-good | 最近一次成功解析并入库的快照 |
| stale | 数据超过新鲜度阈值，但仍可展示 |
| tier | 拓扑分层：0 边缘、1 核心、2 服务、3 终端 |
| 聚合节点 | 节点过多时按 group 合并的虚拟节点 |
| 只读白名单 | 允许执行的 nexus 只读子命令集合 |
