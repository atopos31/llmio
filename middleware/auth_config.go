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
		slog.Error("invalid boolean environment variable, using safe default",
			"variable", EnvAllowAdminTokenInference,
			"value", raw,
			"effective", false,
			"error", err)
		return false
	}
	return value
}
