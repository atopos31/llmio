package middleware

import (
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atopos31/llmio/common"
	"github.com/gin-gonic/gin"
)

const (
	EnvAdminAuthFailLimit  = "LLMIO_ADMIN_AUTH_FAIL_LIMIT"
	EnvAdminAuthFailWindow = "LLMIO_ADMIN_AUTH_FAIL_WINDOW"

	defaultAdminAuthFailLimit  = 10
	maxAdminAuthFailLimit      = 1000
	defaultAdminAuthFailWindow = time.Minute
	minAdminAuthFailWindow     = time.Second
	maxAdminAuthFailWindow     = 24 * time.Hour

	maxAuthFailureEntries = 4096

	authFailureMarkerKey = "llmio_admin_auth_failure"
	rateLimitedMessage   = "Too many failed authentication attempts, retry later"
)

// AuthRateLimitConfig 是 /api 失败鉴权限流的生效配置。
type AuthRateLimitConfig struct {
	Limit  int
	Window time.Duration
}

// LoadAuthRateLimitConfig 在启动时读取一次限流配置。
//
// limit 默认 10，0 关闭，合法范围 1..1000；window 默认 1m，合法范围 1s..24h。
// 非法或空值回退默认值并记录 Error 日志（变量名、原始值、生效值）。
func LoadAuthRateLimitConfig() AuthRateLimitConfig {
	config := AuthRateLimitConfig{
		Limit:  defaultAdminAuthFailLimit,
		Window: defaultAdminAuthFailWindow,
	}
	if raw, ok := os.LookupEnv(EnvAdminAuthFailLimit); ok {
		value, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || value < 0 || value > maxAdminAuthFailLimit {
			slog.Error("invalid integer environment variable, using default",
				"variable", EnvAdminAuthFailLimit,
				"value", raw,
				"effective", config.Limit)
		} else {
			config.Limit = value
		}
	}
	if raw, ok := os.LookupEnv(EnvAdminAuthFailWindow); ok {
		value, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil || value < minAdminAuthFailWindow || value > maxAdminAuthFailWindow {
			slog.Error("invalid duration environment variable, using default",
				"variable", EnvAdminAuthFailWindow,
				"value", raw,
				"effective", config.Window.String())
		} else {
			config.Window = value
		}
	}
	return config
}

type authFailureEntry struct {
	failures []time.Time
	lastSeen time.Time
}

// authFailureLimiter 是滑动窗口失败日志计数器。
//
// 所有状态由一个互斥锁保护；时间来自 time.Now（含单调时钟读数）。
// 条目上限为 4096：新增身份前先清理过期条目，仍满则淘汰最久未见的身份。
type authFailureLimiter struct {
	mu         sync.Mutex
	limit      int
	window     time.Duration
	now        func() time.Time
	entries    map[string]*authFailureEntry
	maxEntries int
}

func newAuthFailureLimiter(limit int, window time.Duration, now func() time.Time) *authFailureLimiter {
	if now == nil {
		now = time.Now
	}
	return &authFailureLimiter{
		limit:      limit,
		window:     window,
		now:        now,
		entries:    make(map[string]*authFailureEntry),
		maxEntries: maxAuthFailureEntries,
	}
}

func (l *authFailureLimiter) pruneLocked(entry *authFailureEntry, now time.Time) {
	cutoff := now.Add(-l.window)
	drop := 0
	for drop < len(entry.failures) && !entry.failures[drop].After(cutoff) {
		drop++
	}
	if drop > 0 {
		entry.failures = entry.failures[drop:]
	}
}

func (l *authFailureLimiter) pruneExpiredLocked(now time.Time) {
	for identity, entry := range l.entries {
		l.pruneLocked(entry, now)
		if len(entry.failures) == 0 {
			delete(l.entries, identity)
		}
	}
}

func (l *authFailureLimiter) evictLocked(now time.Time) {
	l.pruneExpiredLocked(now)
	for len(l.entries) >= l.maxEntries {
		var oldestIdentity string
		var oldestSeen time.Time
		for identity, entry := range l.entries {
			if oldestIdentity == "" || entry.lastSeen.Before(oldestSeen) {
				oldestIdentity = identity
				oldestSeen = entry.lastSeen
			}
		}
		if oldestIdentity == "" {
			return
		}
		delete(l.entries, oldestIdentity)
	}
}

// tooMany 检查身份在当前窗口内是否已达到失败次数上限。
// 返回 true 时同时返回最早一次失败退出窗口所需的剩余时间。
func (l *authFailureLimiter) tooMany(identity string) (bool, time.Duration) {
	if l == nil || l.limit <= 0 {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.entries[identity]
	if entry == nil {
		return false, 0
	}
	now := l.now()
	entry.lastSeen = now
	l.pruneLocked(entry, now)
	if len(entry.failures) == 0 {
		delete(l.entries, identity)
		return false, 0
	}
	if len(entry.failures) < l.limit {
		return false, 0
	}
	remaining := entry.failures[0].Add(l.window).Sub(now)
	if remaining < 0 {
		remaining = 0
	}
	return true, remaining
}

// recordFailure 记录一次鉴权失败。成功不会调用这里，也不会重置已有失败。
func (l *authFailureLimiter) recordFailure(identity string) {
	if l == nil || l.limit <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	entry := l.entries[identity]
	if entry == nil {
		if len(l.entries) >= l.maxEntries {
			l.evictLocked(now)
		}
		entry = &authFailureEntry{}
		l.entries[identity] = entry
	}
	entry.lastSeen = now
	l.pruneLocked(entry, now)
	entry.failures = append(entry.failures, now)
	if len(entry.failures) > l.limit {
		entry.failures = entry.failures[len(entry.failures)-l.limit:]
	}
}

// markAuthFailure 由 Auth 在凭据非空且比较失败的 401 上设置。
// 其他 401（缺失头、非 Bearer、空凭据、处理器自身）不设置。
func markAuthFailure(c *gin.Context) {
	c.Set(authFailureMarkerKey, true)
}

func hasAuthFailureMarker(c *gin.Context) bool {
	value, ok := c.Get(authFailureMarkerKey)
	if !ok {
		return false
	}
	failed, _ := value.(bool)
	return failed
}

func hasSubmittedCredential(c *gin.Context) bool {
	if values := c.Request.Header.Values(AdminTokenHeader); len(values) > 0 {
		return hasNonEmptyHeaderValue(values)
	}
	parts := strings.SplitN(c.GetHeader("Authorization"), " ", 2)
	return len(parts) == 2 && parts[0] == "Bearer" && parts[1] != ""
}

func writeRateLimited(c *gin.Context, retryAfter time.Duration) {
	seconds := int(math.Ceil(retryAfter.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	c.Header("Retry-After", strconv.Itoa(seconds))
	c.Header("Cache-Control", "no-store")
	common.ErrorWithHttpStatus(c, http.StatusTooManyRequests, http.StatusTooManyRequests, rateLimitedMessage)
	c.Abort()
}

func adminAuthRateLimitMiddleware(limiter *authFailureLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity := ClientIdentity(c.ClientIP())
		if hasSubmittedCredential(c) {
			if limited, remaining := limiter.tooMany(identity); limited {
				writeRateLimited(c, remaining)
				return
			}
		}
		c.Next()
		if hasAuthFailureMarker(c) {
			limiter.recordFailure(identity)
		}
	}
}

// AdminAuthRateLimit 对 /api 的失败鉴权做滑动窗口限流。
// limit 为 0 时关闭；必须挂在 Auth 之前，且只挂在 /api 分组。
func AdminAuthRateLimit(limit int, window time.Duration) gin.HandlerFunc {
	if limit <= 0 {
		return func(c *gin.Context) {
			c.Next()
		}
	}
	return adminAuthRateLimitMiddleware(newAuthFailureLimiter(limit, window, time.Now))
}
