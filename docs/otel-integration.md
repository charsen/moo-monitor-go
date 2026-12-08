# OpenTelemetry 与 Monitor 的协作边界

本文记录对 Laravel Go OpenTelemetry 实现的核对结果，以及 moo-monitor-go 的接入原则和分阶段计划。事实以当前依赖版本（`go.laravel.com v0.2.0`、`go.opentelemetry.io/otel v1.47.0`）为准。

## Laravel Go 已经提供什么

- HTTP 请求、console command、queued job、database query、cache、Redis、mail、SMS、outgoing HTTP 都有自动 span。
- HTTP server span 在 `web/kernel.go` 开始，路由匹配后重命名为 `METHOD route`，写入 `http.route`、`http.response.status_code`；5xx 通过 `telemetry.End` 标记失败。
- DB span 在 `db/tracing.go` 开始，带 `db.system.name`、`db.operation.name`、`db.collection.name`、`db.query.text`；SQL 文本经过 `telemetry.SanitizeSQL`，字面量替换为 `?`，不导出绑定值。
- 错误摘要由 `internal/telemetry/failure.go` 统一生成 `error.type` 与安全描述，避免把 SQL、Redis 参数、响应体写进 span。
- 传播使用 W3C `traceparent`；`laravel.Options.TracerProvider` 可替换默认 OTLP exporter；未设置 endpoint 且未提供 provider 时 tracing 关闭。
- 采样由 `config.Tracing` 决定；未采样的 trace 不会有 DB/HTTP 子 span。

## Monitor 当前事实

- 本轮之前 monitor 不依赖 OpenTelemetry，记录里没有 trace/span 标识。
- `capture` 只处理显式传入的错误/日志；HTTP adapter 负责 5xx 与 panic。
- slowquery 有完整的 SQL 规范化/脱敏/聚合 Builder；第二阶段已通过 otelspan 消费 DB span（见下）。
- Cloud/MCP 的 wire 格式是兼容边界；记录 `Meta` 是自由 map，新增键不会改变现有字段语义。

## 接入原则

1. Monitor 不创建、不导出 trace，也不替换 Host 的 TracerProvider；它只消费 Host 已经产生的 span 上下文。
2. 核心 SDK 只依赖 OpenTelemetry API（`otel/trace`），不依赖 Laravel Go；Laravel/其它框架适配继续留在 `adapters/`。
3. 采集失败不能改变业务行为；span 读取必须是常量时间、无阻塞、无分配放大（无有效 span 时零分配）。
4. trace 标识属于诊断元数据，不进入异常身份（hash），避免同一错误因 trace 不同被拆成多条。

## 第一阶段（已实现）

`capture` 在写入记录前读取 `trace.SpanContextFromContext(ctx)`；有效时向 `Meta` 增加：

- `trace_id`：32 位十六进制
- `span_id`：16 位十六进制
- `trace_sampled`：bool

规则：

- 调用方显式提供的 `trace_id` 优先，不覆盖。
- 无有效 span 时不添加任何键，也不改变原有 Meta。
- 标签升级（`TagSource`）使用同一份 Meta，避免同一事件先有 trace 后有/无 trace 的不一致。

这使 HTTP 5xx、panic 与日志错误能直接关联到 Laravel Go 导出的 trace；不改变现有 Cloud 字段，只增加可选 meta。

## 第二阶段（已实现）

Host 始终安装一个 lazy TracerProvider wrapper，以便在 Laravel 加载 .env 后决定策略；slow-query、OTEL endpoint 或 failed-span 采集开启时才构建真实 provider：

- 新包 `otelspan` 实现 `sdktrace.SpanProcessor`：只处理带 `db.query.text` 的已采样 span。
- 过滤：`slowquery.Builder.Accept` 负责阈值、SQL 可读性与跳过规则；默认阈值 100ms，可用 `MOO_MONITOR_SLOW_QUERY_THRESHOLD_MS` 覆盖。
- 只使用框架已脱敏的 SQL（字面量为 `?`）；拿不到绑定值，不反推。
- 队列有界（默认 1024）、OnEnd 只做属性读取/阈值过滤与入队、不做 I/O；写盘由 worker 完成，超时 2s，队列满丢弃并计数。
- `At.File/Line` 为空，`Request.Method` 为 CLI：DB span 不携带 HTTP 请求上下文，这是当前的边界。
- Record.Meta 在 buffer 的 updated_at 之外允许附加标量键；trace_id/span_id、db.system/operation/collection 会随记录持久化。
- moo-scaffold-cloud 已扩展 slow_queries 的 trace/span/db 列、intake 映射、详情/MCP/Summary；本地 Go/PHP 协议测试通过，生产部署需执行迁移。

Host 接线：

- Host 始终设置 lazy wrapper；slow 关闭且无 OTEL endpoint 时 Tracer 为 noop，不改变导出行为。
- slow 关闭但有 OTEL endpoint 时，wrapper 重建与 Laravel 相同的 exporter/resource/sampler，保持原有导出。
- slow 开启时在 provider 上增加 monitor processor；没有 endpoint 时也建立本地 provider，因此不接 trace 后端也能采集慢查询。
- 自定义 provider 保留 cfg.Tracing 的 OTLP endpoint/headers、resource、sampler；exporter 创建失败只记录日志（slow 开启时采集继续）。
- 存储根目录由 `MOO_MONITOR_ROOT` 指定（默认 `storage/monitor`），不存在时以 0700 创建；必须是私有目录。
- 已有只读 HTTP 接口 /api/monitor/slow；Cloud/MCP 读取与同步尚未接入，默认关闭，buffer 默认 DailyCap 10、MaxOpen 500。
- GET /api/monitor/trace?trace_id=... 按 trace 关联 runtime 记录与 slow-query；非法 id 400，未登录 401。
- 采样边界已确认：父 span 未采样时 DB span 不存在，**未采样 trace 不产生慢查询记录**。

### 失败 span 采集

otelspan.ErrorProcessor 消费状态为 Error 的非 server span：

- 跳过 HTTP server span，5xx 继续由 HTTP middleware 记录，避免同一请求重复入库。
- 覆盖 queued job、console command、HTTP client、DB、cache 等 middleware 看不到的失败。
- 使用框架已生成的安全 status description；不读取请求体、SQL 绑定值或响应内容。
- 空 stack：显式传空 frames，避免把 span processor worker 的调用栈伪装成业务栈。
- 元数据保留 span name/kind、error.type、http status、process exit code、db.system/operation、messaging.system。
- Meta 中继续带 trace_id/span_id，可直接和导出 trace 对照。

开关为 MOO_MONITOR_OTEL_ERRORS_ENABLED；slow-query 或 OTLP endpoint 已开启时 error processor 也会一并挂载。

## 第三阶段（待定）

- Cloud/MCP 展示 trace_id/span_id 并提供跳转约定（需核对真实消费方）。
- 错误事件与 trace 的关联查询、按 trace 聚合。
- 其它适配（非 Laravel）复用同一 trace 提取逻辑。

## 验证

- go test ./capture ./slowquery ./otelspan ./cloudsync：trace meta、慢查询字段、failed-span 采集、Cloud traceparent。
- Host 手工验证：开启 MOO_MONITOR_SLOW_QUERY_ENABLED、阈值 0，登录请求 200 后在 MOO_MONITOR_ROOT 生成慢查询记录，含脱敏 SQL、trace_id/span_id 与 db 属性；/api/monitor/slow 返回 200。
- Host 失败 span：单元测试覆盖 client span 采集与 server span 跳过；本轮未构造真实 job/command 失败做端到端。
- 未跑浏览器 E2E：本阶段不改变页面行为。
