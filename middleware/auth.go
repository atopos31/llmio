package middleware

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/atopos31/llmio/common"
	"github.com/atopos31/llmio/consts"
	"github.com/atopos31/llmio/service"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"gorm.io/gorm"
)

// inferenceAdminTokenRejectedMessage 是关闭管理令牌推理后统一的拒绝文案。
// AuthKey 不存在、已停用以及提交的正是管理令牌都返回这一句，避免调用方据此
// 判断自己是否命中了管理令牌。
const inferenceAdminTokenRejectedMessage = "Invalid token. If this is the console TOKEN, create an AuthKey in the console and use it for inference."

// AdminTokenHeader 是 /api 管理接口的专用令牌请求头，值为原始令牌（不带 Bearer 前缀）。
const AdminTokenHeader = "X-LLMIO-Admin-Token"

// AuthConfig 是推理入口与 /api 鉴权共用的管理令牌配置。
// 启动时读取一次，之后保持不变。
type AuthConfig struct {
	AdminToken string
	// AllowAdminTokenInference 为 false 时，管理令牌只用于管理接口；
	// 推理入口必须使用 AuthKey。
	AllowAdminTokenInference bool
}

// 用于系统数据操作相关鉴权
//
// /api 接受两种携带方式：
//   - X-LLMIO-Admin-Token：专用头，值为原始令牌，不带 Bearer 前缀；存在时只比较该头，
//     即使为空也不回落 Authorization（新前端使用）。
//   - Authorization: Bearer：兼容脚本与旧缓存前端。
//
// 所有 /api 的 401 都带 WWW-Authenticate: Bearer realm="llmio"。
func Auth(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 不设置token，则不进行验证
		if token == "" {
			return
		}

		if values := c.Request.Header.Values(AdminTokenHeader); len(values) > 0 {
			if len(values) > 1 {
				if hasNonEmptyHeaderValue(values) {
					markAuthFailure(c)
				}
				apiUnauthorized(c, "Invalid token")
				return
			}
			tokenString := values[0]
			if !secureTokenEqual(tokenString, token) {
				if tokenString != "" {
					markAuthFailure(c)
				}
				apiUnauthorized(c, "Invalid token")
				return
			}
			return
		}

		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			apiUnauthorized(c, "Authorization header is missing")
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if !(len(parts) == 2 && parts[0] == "Bearer") {
			apiUnauthorized(c, "Invalid authorization header")
			return
		}

		tokenString := parts[1]
		if !secureTokenEqual(tokenString, token) {
			// 只有"凭据非空且比较失败"的 401 计入失败限流；
			// 空凭据、缺失头、非 Bearer 方案、空专用头与处理器自身 401 不设置标记。
			if tokenString != "" {
				markAuthFailure(c)
			}
			apiUnauthorized(c, "Invalid token")
			return
		}
	}
}

func hasNonEmptyHeaderValue(values []string) bool {
	for _, value := range values {
		if value != "" {
			return true
		}
	}
	return false
}

func apiUnauthorized(c *gin.Context, message string) {
	c.Header("WWW-Authenticate", `Bearer realm="llmio"`)
	common.ErrorWithHttpStatus(c, http.StatusUnauthorized, http.StatusUnauthorized, message)
	c.Abort()
}

// secureTokenEqual 先对两侧做 SHA-256 再定长比较。
// 预哈希让比较长度固定为 32 字节，比较耗时不会随令牌长度变化。
func secureTokenEqual(a, b string) bool {
	left := sha256.Sum256([]byte(a))
	right := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(left[:], right[:]) == 1
}

// bearerKey 从 Authorization 头里取出 Bearer 凭据；不是 Bearer 形态（或为空）返回空串。
//
// 抽出来是因为两个入口共用同一套解析：OpenAI 侧本来就只有这一种形态，
// Anthropic 侧除此之外还收 x-api-key（见 AuthAnthropic）。
func bearerKey(header string) string {
	parts := strings.SplitN(header, " ", 2)
	if len(parts) == 2 && parts[0] == "Bearer" {
		return parts[1]
	}
	return ""
}

// 用于OpenAI接口鉴权
func AuthOpenAI(config AuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		checkAuthKey(c, bearerKey(c.GetHeader("Authorization")), config)
	}
}

// 用于Anthropic接口鉴权
//
// 两种携带方式都收，因为客户端有两种约定：
//   - x-api-key：Anthropic 原生。Claude Code 读的是 ANTHROPIC_API_KEY；
//   - Authorization: Bearer：Claude Code 读 ANTHROPIC_AUTH_TOKEN 时发的就是它（issue #38）。
//
// 两者都在时 **x-api-key 优先**。优先级写死才可预期：否则"哪个头生效"会随客户端
// 的实现细节漂移，而 401 现场看不出是哪一半出的问题。
func AuthAnthropic(config AuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		authKey := c.GetHeader("x-api-key")
		if authKey == "" {
			authKey = bearerKey(c.GetHeader("Authorization"))
		}
		checkAuthKey(c, authKey, config)
	}
}

// 用于Gemini原生接口鉴权
func AuthGemini(config AuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.GetHeader("x-goog-api-key")
		checkAuthKey(c, key, config)
	}
}

func checkAuthKey(c *gin.Context, key string, config AuthConfig) {
	ctx := c.Request.Context()
	// 系统中未配置 Token 时允许访问所有模型（管理令牌隔离与失败限流均不生效）
	if config.AdminToken == "" {
		setAllowAllModels(c)
		return
	}
	// 如果key为空 则拒绝访问
	if key == "" {
		common.ErrorWithHttpStatus(c, http.StatusUnauthorized, http.StatusUnauthorized, "Authorization key is missing")
		c.Abort()
		return
	}
	// 允许管理令牌用于推理时，命中后直接授予全部模型权限，不查询数据库
	if config.AllowAdminTokenInference && secureTokenEqual(key, config.AdminToken) {
		setAllowAllModels(c)
		return
	}

	authKey, err := service.GetAuthKey(ctx, key)
	if err != nil {
		handleAuthKeyLookupError(c, err, config.AllowAdminTokenInference)
		return
	}
	// 关闭管理令牌推理时，所有非空键都先走数据库查询，再判断是否为管理令牌；
	// 即使数据库里存在同值的 AuthKey，也按管理令牌拒绝。
	if !config.AllowAdminTokenInference && secureTokenEqual(key, config.AdminToken) {
		common.ErrorWithHttpStatus(c, http.StatusUnauthorized, http.StatusUnauthorized, inferenceAdminTokenRejectedMessage)
		c.Abort()
		return
	}
	// 检查是否过期
	if authKey.ExpiresAt != nil && authKey.ExpiresAt.Before(time.Now()) {
		common.ErrorWithHttpStatus(c, http.StatusUnauthorized, http.StatusUnauthorized, "Token has expired")
		c.Abort()
		return
	}
	// 更新使用次数入队：DB 写入仍由后台批量执行；同步入队以便在请求协程里
	// 捕获 DB 句柄，避免后台 goroutine 与测试替换全局 DB 产生竞争。
	service.KeyUpdate(authKey.ID, time.Now())

	ctx = context.WithValue(ctx, consts.ContextKeyAuthKeyID, authKey.ID)
	ctx = context.WithValue(ctx, consts.ContextKeyAuthKeyIOLog, lo.FromPtrOr(authKey.IOLog, false))

	allowAll := lo.FromPtrOr(authKey.AllowAll, false)
	ctx = context.WithValue(ctx, consts.ContextKeyAllowAllModel, allowAll)
	// 如果不允许所有模型 则设置允许的模型列表
	if !allowAll {
		ctx = context.WithValue(ctx, consts.ContextKeyAllowModels, authKey.Models)
	}

	c.Request = c.Request.WithContext(ctx)
}

func setAllowAllModels(c *gin.Context) {
	ctx := context.WithValue(c.Request.Context(), consts.ContextKeyAllowAllModel, true)
	c.Request = c.Request.WithContext(ctx)
}

// handleAuthKeyLookupError 把库错误映射为响应状态。
// 关闭管理令牌推理时，键不存在统一走 inferenceAdminTokenRejectedMessage，
// 与命中管理令牌的响应保持一致；库错误（忙、取消、其他）对管理令牌同样生效。
func handleAuthKeyLookupError(c *gin.Context, err error, allowAdminTokenInference bool) {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// 等待者自己的 ctx 断了或 lookup 预算用完：重试可解，不是键的问题
		c.Header("Retry-After", "1")
		common.ErrorWithHttpStatus(c, http.StatusServiceUnavailable, http.StatusServiceUnavailable, "auth key lookup canceled, retry")
	case errors.Is(err, gorm.ErrRecordNotFound):
		message := "Invalid token"
		if !allowAdminTokenInference {
			message = inferenceAdminTokenRejectedMessage
		}
		common.ErrorWithHttpStatus(c, http.StatusUnauthorized, http.StatusUnauthorized, message)
	case service.IsBusyErr(err):
		// 撞锁：让客户端稍后重试，而不是丢掉钥匙
		c.Header("Retry-After", "1")
		common.ErrorWithHttpStatus(c, http.StatusServiceUnavailable, http.StatusServiceUnavailable, "auth key lookup failed: database is busy, retry")
	default:
		slog.Error("auth key lookup failed", "error", err)
		common.ErrorWithHttpStatus(c, http.StatusInternalServerError, http.StatusInternalServerError, "auth key lookup failed")
	}
	c.Abort()
}
