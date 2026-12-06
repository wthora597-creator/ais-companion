package localapi

import (
	"net/http"
	"strings"
)

// ErrorExplanation provides a machine-readable code together with a truthful
// Chinese explanation and actionable suggestion for UI and diagnostics.
type ErrorExplanation struct {
	Code       string `json:"code"`
	HTTPStatus int    `json:"http_status"`
	Category   string `json:"category"`
	Title      string `json:"title"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
}

var errorCatalog = []ErrorExplanation{
	{
		Code:       "service_not_running",
		HTTPStatus: http.StatusServiceUnavailable,
		Category:   "service",
		Title:      "本地服务未启动",
		Message:    "AIS 本地伴侣服务尚未启动或已停止。",
		Suggestion: "请在伴侣中点击「启动服务」，待状态变为运行中后再从酒馆发起请求。",
	},
	{
		Code:       "port_unavailable",
		HTTPStatus: http.StatusServiceUnavailable,
		Category:   "service",
		Title:      "本地监听端口被占用",
		Message:    "配置的 127.0.0.1 本地监听端口已被其他进程占用。",
		Suggestion: "请关闭占用端口的程序，或在伴侣配置中更换其他可用本地端口后重新启动服务。",
	},
	{
		Code:       "unauthorized",
		HTTPStatus: http.StatusUnauthorized,
		Category:   "auth",
		Title:      "配对认证失败",
		Message:    "请求缺少有效的 Bearer 配对密钥，或携带了非法跨源头。",
		Suggestion: "请从伴侣复制当前配对密钥，并粘贴到酒馆的 Custom OpenAI API Key 栏位中。",
	},
	{
		Code:       "account_not_configured",
		HTTPStatus: http.StatusForbidden,
		Category:   "account",
		Title:      "尚未配置活动账户",
		Message:    "当前没有已启用的在线账户，无法调用在线模型。",
		Suggestion: "请在伴侣中导入 Google AI Studio Cookie 或会话文件并设为活动账户。",
	},
	{
		Code:       "account_auth_expired",
		HTTPStatus: http.StatusUnauthorized,
		Category:   "account",
		Title:      "账户会话已失效",
		Message:    "当前 Google 账户会话已过期或被上游吊销。",
		Suggestion: "请在浏览器重新登录 Google AI Studio，导出最新 Cookie/会话文件并更新该账户凭据。",
	},
	{
		Code:       "account_restricted",
		HTTPStatus: http.StatusForbidden,
		Category:   "account",
		Title:      "账户访问受限",
		Message:    "Google AI Studio 拒绝了当前账户的访问权限。",
		Suggestion: "请检查该 Google 账户在 AI Studio 网页端的状态、地区或条款同意情况，或切换其他账户。",
	},
	{
		Code:       "model_permission_denied",
		HTTPStatus: http.StatusForbidden,
		Category:   "model",
		Title:      "模型权限不足",
		Message:    "当前账户无权访问所选模型（上游返回 PERMISSION_DENIED），不影响账户其他可用模型。",
		Suggestion: "请刷新模型列表并选择当前账户有权访问的其他模型。",
	},
	{
		Code:       "model_not_found",
		HTTPStatus: http.StatusNotFound,
		Category:   "model",
		Title:      "模型不存在",
		Message:    "当前活动账户的模型目录中不包含所请求的模型。",
		Suggestion: "请在伴侣刷新活动账户的模型目录，并在酒馆重新拉取并选择可用模型。",
	},
	{
		Code:       "unsupported_feature",
		HTTPStatus: http.StatusBadRequest,
		Category:   "model",
		Title:      "模型或协议能力不支持",
		Message:    "所选模型不支持请求中使用的扩展能力（如工具调用），或请求包含当前版本不支持的功能（如多模态）。",
		Suggestion: "请切换支持对应能力的模型，或关闭当前预设中的不支持项后重试。",
	},
	{
		Code:       "quota",
		HTTPStatus: http.StatusTooManyRequests,
		Category:   "upstream",
		Title:      "上游限流或配额不足",
		Message:    "上游 Google AI Studio 返回限流或配额超限（429）。",
		Suggestion: "请稍等片刻后重试，或降低请求频率；伴侣不会自动轮换其他账户以绕过上游限额。",
	},
	{
		Code:       "queue_full",
		HTTPStatus: http.StatusTooManyRequests,
		Category:   "scheduler",
		Title:      "本地请求队列已满",
		Message:    "当前已有正在执行的请求且等待队列已达上限。",
		Suggestion: "请等待现有请求完成、取消多余请求，或在配置中适当增大最大等待队列容量。",
	},
	{
		Code:       "queue_timeout",
		HTTPStatus: http.StatusGatewayTimeout,
		Category:   "scheduler",
		Title:      "请求排队超时",
		Message:    "请求在本地队列中等待超过配置的排队超时时间仍未轮到执行。",
		Suggestion: "请等待前序长文本生成完成后重试，或在配置中调大排队超时时间。",
	},
	{
		Code:       "network_error",
		HTTPStatus: http.StatusBadGateway,
		Category:   "network",
		Title:      "网络连接失败",
		Message:    "无法正常连接 Google AI Studio 上游服务。",
		Suggestion: "请检查本机网络连通性、VPN 或系统代理设置后重试。",
	},
	{
		Code:       "proxy_config_error",
		HTTPStatus: http.StatusBadRequest,
		Category:   "network",
		Title:      "代理配置错误",
		Message:    "代理协议、主机地址、端口或认证配置格式无效。",
		Suggestion: "请核对代理模式（跟随系统/直连/HTTP/HTTPS/SOCKS5）与主机端口（1-65535）并重新测试连接。",
	},
	{
		Code:       "proxy_connect_error",
		HTTPStatus: http.StatusBadGateway,
		Category:   "network",
		Title:      "代理连接失败",
		Message:    "无法连接到已配置的代理服务器，或代理握手/认证失败。",
		Suggestion: "请确认本地或远程代理服务已启动、协议类型匹配，且用户名密码正确。",
	},
	{
		Code:       "request_timeout",
		HTTPStatus: http.StatusGatewayTimeout,
		Category:   "upstream",
		Title:      "上游生成超时",
		Message:    "上游响应长时间无新输出或总耗时超过限制。",
		Suggestion: "请缩短输入上下文或降低输出长度后重试。",
	},
	{
		Code:       "upstream_stream_interrupted",
		HTTPStatus: http.StatusBadGateway,
		Category:   "upstream",
		Title:      "流式连接中断",
		Message:    "上游响应流在返回完成标记前意外断开。",
		Suggestion: "通常为网络波动或上游临时中断，请重新发起请求。",
	},
	{
		Code:       "content_filter",
		HTTPStatus: http.StatusBadRequest,
		Category:   "upstream",
		Title:      "内容策略终止",
		Message:    "上游内容安全策略拦截了本次输入或生成结果。",
		Suggestion: "请调整提示词或对话上下文后重试。",
	},
	{
		Code:       "tool_call_error",
		HTTPStatus: http.StatusBadGateway,
		Category:   "protocol",
		Title:      "工具调用异常",
		Message:    "工具调用参数校验失败，或上游返回了格式异常的工具调用结果。",
		Suggestion: "请检查酒馆工具定义 Schema 是否合规，或重试本次生成。",
	},
	{
		Code:       "structured_output_unsupported",
		HTTPStatus: http.StatusBadRequest,
		Category:   "protocol",
		Title:      "结构化输出不支持",
		Message:    "所选模型或当前通道不支持所请求的 JSON Schema 结构化输出配置。",
		Suggestion: "请切换支持结构化输出的模型，或简化 Schema 关键字后重试。",
	},
	{
		Code:       "core_initialization_failed",
		HTTPStatus: http.StatusInternalServerError,
		Category:   "runtime",
		Title:      "核心运行时异常",
		Message:    "伴侣核心引擎或内置 SpiderMonkey 运行时初始化失败。",
		Suggestion: "请导出脱敏诊断报告检查架构/运行环境，并尝试重启伴侣。",
	},
	{
		Code:       "cancelled",
		HTTPStatus: 499,
		Category:   "client",
		Title:      "用户主动取消",
		Message:    "请求在排队或生成期间被客户端或用户主动取消。",
		Suggestion: "如需继续，可直接重新发起请求。",
	},
	{
		Code:       "reauth_required",
		HTTPStatus: http.StatusUnauthorized,
		Category:   "account",
		Title:      "需要重新认证账户",
		Message:    "当前活动账户会话已失效或访问受限，服务已停止自动重试等待用户介入。",
		Suggestion: "请在伴侣中重新导入最新的 Google AI Studio Cookie 或切换其他可用账户。",
	},
	{
		Code:       "network_recovering",
		HTTPStatus: http.StatusServiceUnavailable,
		Category:   "network",
		Title:      "网络恢复中",
		Message:    "检测到网络环境、VPN 或代理发生变化，伴侣正在重新建立连接。",
		Suggestion: "请稍候片刻待恢复完成后发起新请求；无需手动重启伴侣。",
	},
	{
		Code:       "runtime_recovering",
		HTTPStatus: http.StatusServiceUnavailable,
		Category:   "runtime",
		Title:      "核心运行时恢复中",
		Message:    "伴侣正在重新初始化核心运行时或同步模型目录。",
		Suggestion: "请稍候数秒待状态恢复为运行中。",
	},
	{
		Code:       "update_check_failed",
		HTTPStatus: http.StatusBadGateway,
		Category:   "update",
		Title:      "检查更新失败",
		Message:    "无法从发行源获取最新版本信息。",
		Suggestion: "请检查网络或代理设置后重新手动检查更新。",
	},
	{
		Code:       "update_download_failed",
		HTTPStatus: http.StatusBadGateway,
		Category:   "update",
		Title:      "更新下载失败",
		Message:    "下载更新包期间发生网络中断或写入失败。",
		Suggestion: "可重新发起下载，当前已安装版本未受影响。",
	},
	{
		Code:       "update_verify_failed",
		HTTPStatus: http.StatusBadRequest,
		Category:   "update",
		Title:      "更新包校验失败",
		Message:    "下载文件 SHA-256 哈希或包体完整性校验未通过。",
		Suggestion: "已拒绝并清理损坏文件，请重新下载官方发行包。",
	},
	{
		Code:       "update_signature_invalid",
		HTTPStatus: http.StatusForbidden,
		Category:   "update",
		Title:      "更新签名验证失败",
		Message:    "更新包签名与可信发行者证书指纹不匹配或签名损坏。",
		Suggestion: "出于安全保护已终止升级，请仅使用官方可信发行渠道的签名包。",
	},
	{
		Code:       "update_busy_generating",
		HTTPStatus: http.StatusConflict,
		Category:   "update",
		Title:      "正在生成中暂缓升级",
		Message:    "当前存在正在执行的模型生成请求，为避免中断生成暂不自动重启更新。",
		Suggestion: "请等待当前对话完成后再执行安装升级。",
	},
	{
		Code:       "fatal_error",
		HTTPStatus: http.StatusInternalServerError,
		Category:   "runtime",
		Title:      "不可自动恢复故障",
		Message:    "伴侣发生无法自动恢复的严重异常，已停止自动重启循环。",
		Suggestion: "请导出脱敏诊断报告检查具体原因后手动修复并重启。",
	},
}

var errorCatalogByCode = func() map[string]ErrorExplanation {
	m := make(map[string]ErrorExplanation, len(errorCatalog))
	for _, item := range errorCatalog {
		m[item.Code] = item
	}
	return m
}()

// AllErrorCatalog returns a copy of the unified Chinese error explanation table.
func AllErrorCatalog() []ErrorExplanation {
	return append([]ErrorExplanation(nil), errorCatalog...)
}

// ExplainError looks up a machine-readable error code (including prefixed detail
// codes like "content_filter:upstream_blocked_safety") and returns its explanation.
func ExplainError(code string) ErrorExplanation {
	normalized := strings.TrimSpace(code)
	if normalized == "" {
		return ErrorExplanation{
			Code:       "ok",
			HTTPStatus: http.StatusOK,
			Category:   "ok",
			Title:      "正常",
			Message:    "无错误。",
			Suggestion: "",
		}
	}
	if item, ok := errorCatalogByCode[normalized]; ok {
		return item
	}
	// Strip detail suffix (e.g. "unsupported_feature:model_tools_unsupported").
	base, detail, hasDetail := strings.Cut(normalized, ":")
	if hasDetail {
		if item, ok := errorCatalogByCode[detail]; ok {
			item.Code = normalized
			return item
		}
		if detail == "upstream_abnormal_malformed_function_call" || detail == "upstream_abnormal_unexpected_tool_call" {
			item := errorCatalogByCode["tool_call_error"]
			item.Code = normalized
			return item
		}
		if item, ok := errorCatalogByCode[base]; ok {
			item.Code = normalized
			return item
		}
	}
	switch base {
	case "body_too_large":
		return ErrorExplanation{Code: normalized, HTTPStatus: http.StatusRequestEntityTooLarge, Category: "request", Title: "请求体过大", Message: "请缩短消息或移除大型附件后重试。"}
	case "not_found":
		return ErrorExplanation{Code: normalized, HTTPStatus: http.StatusNotFound, Category: "request", Title: "接口或方法不存在", Message: "请求的接口路由或控制方法不存在。", Suggestion: "请检查客户端版本或请求路径。"}
	case "host_forbidden":
		return ErrorExplanation{Code: normalized, HTTPStatus: http.StatusForbidden, Category: "auth", Title: "主机头被拒绝", Message: "仅允许使用伴侣当前环回地址（127.0.0.1:端口）访问本地服务。", Suggestion: "请使用伴侣应用显示的本地接口地址。"}
	case "account_verifying":
		return ErrorExplanation{Code: normalized, HTTPStatus: http.StatusServiceUnavailable, Category: "account", Title: "正在验证账户", Message: "正在在线验证本机账户并刷新模型目录，请稍候片刻再试。", Suggestion: "等待验证完成后重试请求。"}
	case "fixture_session_required", "fixture_session_ended":
		return ErrorExplanation{Code: normalized, HTTPStatus: http.StatusForbidden, Category: "account", Title: "离线测试会话未就绪", Message: "离线测试会话未启动或已结束。", Suggestion: "请在伴侣中重新启动离线测试会话。"}
	case "client_write_failed":
		return ErrorExplanation{Code: normalized, HTTPStatus: 499, Category: "request", Title: "客户端写入中断", Message: "向本地客户端写回响应时连接已断开。", Suggestion: "如非主动取消，请检查宿主客户端连接状态后重试。"}
	case "invalid_input", "invalid_json", "invalid_settings", "context_length_exceeded", "unsupported_content_type", "unsupported_tool_type", "unsupported_tool_choice":
		title := "请求参数无效"
		message := "请检查模型、消息和生成参数后重试。"
		if base == "context_length_exceeded" {
			title, message = "上下文过长", "请缩短上下文后重试。"
		} else if base == "invalid_settings" {
			title, message = "启动配置无效", "伴侣工作进程启动配置格式错误。"
		}
		return ErrorExplanation{Code: normalized, HTTPStatus: http.StatusBadRequest, Category: "request", Title: title, Message: message}
	}
	// Map aliases to canonical explanations without masking real code.
	alias := ""
	switch normalized {
	case "busy":
		alias = "queue_full"
	case "upstream_rate_limited":
		alias = "quota"
	case "account_unavailable", "account_session_ended":
		alias = "account_not_configured"
	case "model_tools_unsupported":
		alias = "unsupported_feature"
	case "runtime_error", "worker_start_failed", "worker_exited", "native_load_failed":
		alias = "core_initialization_failed"
	case "upstream_abnormal_malformed_function_call", "upstream_abnormal_unexpected_tool_call", "upstream_abnormal_malformed_response", "generation_failed:upstream_abnormal_malformed_response":
		alias = "tool_call_error"
	}
	if alias != "" {
		if item, ok := errorCatalogByCode[alias]; ok {
			item.Code = normalized
			return item
		}
	}
	return ErrorExplanation{
		Code:       normalized,
		HTTPStatus: http.StatusBadGateway,
		Category:   "upstream",
		Title:      "请求处理失败",
		Message:    "发生上游或内部错误（" + normalized + "）。",
		Suggestion: "请重试请求；若持续出现，请导出脱敏诊断报告排查。",
	}
}
