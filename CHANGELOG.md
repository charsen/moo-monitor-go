# Changelog

## v0.1.10 - 2026-12-28

- 升级 Laravel Go 到 `v0.7.0`。
- Host 通过 `Errors.Respond` 返回替换后的错误响应时，已由日志捕获的框架 5xx 不再在 HTTP 中间件重复记录。
- 优化采集与同步热路径：Snapshot/游标排序预先解析时间戳，来源规范化与记录哈希减少分配，缓冲路径校验复用单次检查结果。

## v0.1.7 - 2026-12-13

- Laravel 包的 5xx 采集中间件改挂全局栈，覆盖 Bare 路由。
- 新增 `Package.WithIdentity`，Host 可向采集记录注入身份。
