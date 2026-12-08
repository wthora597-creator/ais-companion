# 后续版本待办清单（Tasks）

> 面向 `v1.0.0` 之后的迭代任务。遵循高信噪比原则，仅记录明确需求、准确代码落点与验收条件。

## P2 · 诊断与错误处理体验优化

### [ ] 拆分 `ErrTransientServer`（上游 5xx / RPC 13、14）为独立错误码 `upstream_unavailable`

- **背景**：当前 `internal/localapi/server.go` 将 `core.ErrTransientServer`（Google AI Studio 上游返回 HTTP 5xx 或 gRPC `13 INTERNAL` / `14 UNAVAILABLE`）映射为 `network_error` 前缀（如 `network_error:upstream_rpc_14`）。查 `internal/localapi/errors.go` 解释表时会套用「网络连接失败 / 无法正常连接 Google AI Studio 上游服务」，容易让用户误以为本机梯子或代理完全不通（实际账户已 `online_ready`、模型列表可拉取，仅上游推理端过载或临时拒服）。
- **改动范围**：
  1. `internal/localapi/server.go`（`case errors.Is(err, core.ErrTransientServer):`）：拆为独立错误码 `upstream_unavailable`（诊断码 `upstream_unavailable:upstream_rpc_14` 等），保留 HTTP 502 与 `ModelStatusTemporarilyUnavailable`，不再与本地 `core.ErrNetwork` 混用 `network_error`。
  2. `internal/localapi/errors.go`：在错误码解释目录新增 `upstream_unavailable` 条目（Category `upstream`，标题如「上游服务暂时不可用」，明确说明 Google AI Studio 返回 5xx / RPC 13/14，建议切换模型、更换代理出口节点或稍后重试）。
  3. `docs/ui-contract.md`：同步将 `upstream_unavailable` 纳入错误码目录（注意**不要改动** `account_state` 的 `network_error` 枚举，三端 UI 与扩展仍复用 `account_state === "network_error"`）。
  4. 同步更新 `internal/localapi/` 相关断言测试（如 `v054_test.go` 等）并补充 `ErrTransientServer` → `upstream_unavailable` 单测。
- **验收条件**：
  - 上游返回 503 / RPC 14 且重试耗尽时，HTTP 502 返回 `error.code = "upstream_unavailable"`，`diagnostics.last_error = "upstream_unavailable:upstream_rpc_14"`，`last_error_explanation` 准确展示上游过载/不可用说明。
  - 本地网络断连（`core.ErrNetwork`）及账户验证网络失败（`account_state = "network_error"`）行为与三端 UI 展示保持不变。
  - `go test -race -count=1 ./internal/... ./cmd/service` 全量通过。
