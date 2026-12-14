# 集成注册表（示例）

运行时的正式数据源由 platoon 维护：**`platoon/docs/integration-registry.md`**。
本文件是 nexus-ui 仓库内的示例/离线副本，可直接用于本地演示；端口按各项目默认
约定填写，实际部署时以 platoon 仓库中的注册表为准。

nexus-ui 只解析 Markdown 中的 `yaml` 代码块（可有多个，服务列表会合并），
块内格式：

```text
services:
  - name: <唯一服务名>
    base_url: http://127.0.0.1:<port>
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail
```

字段说明：

| 字段 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `name` | 是 | — | 服务唯一名，重复时保留首次出现 |
| `base_url` | 是 | — | `http`/`https` 根地址，末尾 `/` 会被去掉 |
| `health` | 否 | `/healthz` | liveness JSON 路径；也可写完整 URL |
| `metrics` | 否 | `/metrics` | Prometheus 文本或 JSON 路径 |
| `trace` | 否 | `/api/trace/tail` | NDJSON/文本 trace 尾部路径 |

本地演示清单：

```yaml
services:
  - name: platoon
    base_url: http://127.0.0.1:8080
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail

  - name: agent-runtime
    base_url: http://127.0.0.1:8081
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail

  - name: tracekit
    base_url: http://127.0.0.1:8082
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail

  - name: floweye
    base_url: http://127.0.0.1:8083
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail

  - name: watchtower-go
    base_url: http://127.0.0.1:8084
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail

  - name: nexus-ui
    base_url: http://127.0.0.1:8090
    health: /healthz
    metrics: /metrics
    trace: /api/trace/tail
```

启动时默认读取本文件；使用 platoon 的正式注册表时：

```bash
go run ./cmd/nexus-ui -registry /home/appen/repos/platoon/docs/integration-registry.md
# 或
NEXUS_REGISTRY=/home/appen/repos/platoon/docs/integration-registry.md go run ./cmd/nexus-ui
```

`-registry` 优先于环境变量 `NEXUS_REGISTRY`，环境变量优先于默认路径。
注册表读取失败时看板不会 500：会显示警告并沿用上次成功读取的快照。
