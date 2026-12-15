# TODOS

- [x] 当前Monitor本地业务代码与Host消费已交付；2026-11-03全包race、私有PostgreSQL/Redis及受影响Host业务验证已完成，首失败和复验见[全盘矩阵](../go-moo-engine-skeleton/docs/plans/03-reviews/02-full-business-verification.md)。
- [ ] 按[执行队列](docs/execution-queue.md)保留真实 MCP todo 写/私有图片权限、Cloud summary/discard/其它操作、目标部署/跨OS、远端发布解析与目标 MySQL/TLS/生产池验证；SQLite/MySQL 本地双入口已验，SQLServer 按用户决定不测试。
- [x] OTel span 驱动的慢查询采集已接入 Host（默认关闭）；采样边界与 Host TracerProvider 接线见 [OpenTelemetry 协作边界](docs/otel-integration.md)。
- [x] OTel failed-span 采集已接入 Host（默认关闭，MOO_MONITOR_OTEL_ERRORS_ENABLED）；Cloud traceparent 已注入同步请求。
- [ ] Cloud/MCP 展示 trace_id/span_id、慢查询与失败 span 关联。
- [x] slowquery 持久化已允许附加标量 meta，慢查询可保存 trace_id/span_id 与 db.system/operation/collection。
- [x] 已核对旧 Cloud intake：额外 meta 被接收但仅读取 updated_at，不会落库；已由下条扩展修复。
- [x] Cloud 端 slow_queries trace/span/db 列、intake、详情/MCP/Summary 代码已完成；生产迁移与真实环境验证待部署。

- [x] 单条runtime记录的Go/Laravel Go版本接收、持久化、读回、Markdown/UI已接通并在2026-11-03线上验证（`e9af916`，[兼容设计](docs/plans/cloud-go-compatibility.md)）；迁移已Ran，实际runtimes/get返回go/laravel且php/laravel为空，历史记录不伪造版本。
