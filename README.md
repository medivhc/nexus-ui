# nexus-ui
**Nexus 全网可视化总控台。** 设备/服务/流量/巡检状态一张图，Web 优先（移动端适配），手机直接看全网。数据源：nexus CLI JSON（ls/service/status/manage）+ floweye/tracekit。

## I3 驾驶舱（分支 `i3-dashboard`）

```bash
go run ./cmd/nexus-ui \
  -registry ../platoon/docs/integration-registry.md \
  -addr 127.0.0.1:8090
```

- `GET /`：服务端渲染看板（health / metrics 摘要 / trace 尾部，15 秒自动刷新）
- `GET /api/dashboard`：统一聚合 JSON（`generated_at`、`summary`、`services[]`）
- `POST /api/redispatch`：`{"work_package":"...","reason":"..."}`，转发到
  `PLATOON_REDISPATCH_URL`，有 `PLATOON_TOKEN` 时携带 Bearer
- `GET /healthz`：自身存活；此外仅 GET/HEAD 只读，其他方法 405

注册表是 Markdown 中的 `yaml` 代码块，默认路径 `docs/integration-registry.md`，
可用 `-registry` 或 `NEXUS_REGISTRY` 覆盖；正式数据源是 platoon 的
`docs/integration-registry.md`。每个服务三路并发采集、3 秒超时，单路失败只记录
`errors[]`，不拖垮整页；trace 保留最后 20 行。

详细说明见 [`docs/I3.md`](docs/I3.md)，示例注册表见
[`docs/integration-registry.md`](docs/integration-registry.md)。
