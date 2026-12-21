package middleware

import (
	"log/slog"
	"os"
	"strconv"
)

// EnvAllowAdminTokenInference 控制管理令牌是否可以直接用于推理入口。
const EnvAllowAdminTokenInference = "LLMIO_ALLOW_ADMIN_TOKEN_INFERENCE"

// LoadAllowAdminTokenInference 在启动时读取一次 LLMIO_ALLOW_ADMIN_TOKEN_INFERENCE。
//
// 未设置时默认 true，保持既有行为。显式空值或无法解析的值按 false 处理并记录
// Error 日志：配置错误时失败关闭，避免管理令牌继续暴露在推理入口。
func LoadAllowAdminTokenInference() bool {
	raw, ok := os.LookupEnv(EnvAllowAdminTokenInference)
	if !ok {
		return true
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		// 不记录 raw 与 ParseBool 返回的 error（strconv.ParseBool 的报错原文包含输入值），
		// 避免运维误把 TOKEN 或 API Key 粘贴到该变量时明文落盘。
		slog.Error("invalid boolean environment variable, using safe default",
			"variable", EnvAllowAdminTokenInference,
			"value_length", len(raw),
			"effective", false)
		return false
	}
	return value
}
