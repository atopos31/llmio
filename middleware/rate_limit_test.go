package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atopos31/llmio/common"
	"github.com/gin-gonic/gin"
)

type fakeLimiterClock struct {
	mu      sync.Mutex
	current time.Time
}

func newFakeLimiterClock(t time.Time) *fakeLimiterClock {
	return &fakeLimiterClock{current: t}
}

func (f *fakeLimiterClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current
}

func (f *fakeLimiterClock) Advance(d time.Duration) {
	f.mu.Lock()
	f.current = f.current.Add(d)
	f.mu.Unlock()
}

func TestLoadAuthRateLimitConfig_Limit(t *testing.T) {
	cases := []struct {
		name        string
		value       *string
		want        int
		wantInvalid bool
	}{
		{"未设置默认 10", nil, 10, false},
		{"0 关闭", stringPtr("0"), 0, false},
		{"1 合法", stringPtr("1"), 1, false},
		{"1000 合法", stringPtr("1000"), 1000, false},
		{"负数回退", stringPtr("-1"), 10, true},
		{"超过上限回退", stringPtr("1001"), 10, true},
		{"非数字回退", stringPtr("abc"), 10, true},
		{"空值回退", stringPtr(""), 10, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withEnv(t, EnvAdminAuthFailLimit, tc.value)
			withEnv(t, EnvAdminAuthFailWindow, nil)
			logs := captureSlog(t)

			got := LoadAuthRateLimitConfig().Limit
			if got != tc.want {
				t.Fatalf("Limit = %d, want %d", got, tc.want)
			}
			output := logs.String()
			if tc.wantInvalid {
				if !strings.Contains(output, EnvAdminAuthFailLimit) {
					t.Errorf("错误日志缺少变量名：%q", output)
				}
				if tc.value != nil && !strings.Contains(output, *tc.value) {
					t.Errorf("错误日志缺少原始值：%q", output)
				}
				if !strings.Contains(output, "effective=10") {
					t.Errorf("错误日志缺少生效值：%q", output)
				}
			} else if output != "" {
				t.Errorf("合法配置不应记录错误日志：%q", output)
			}
		})
	}
}

func TestLoadAuthRateLimitConfig_Window(t *testing.T) {
	cases := []struct {
		name        string
		value       *string
		want        time.Duration
		wantInvalid bool
	}{
		{"未设置默认 1m", nil, time.Minute, false},
		{"1s 合法", stringPtr("1s"), time.Second, false},
		{"90s 合法", stringPtr("90s"), 90 * time.Second, false},
		{"24h 合法", stringPtr("24h"), 24 * time.Hour, false},
		{"0s 回退", stringPtr("0s"), time.Minute, true},
		{"小于 1s 回退", stringPtr("500ms"), time.Minute, true},
		{"超过 24h 回退", stringPtr("24h1s"), time.Minute, true},
		{"非法格式回退", stringPtr("abc"), time.Minute, true},
		{"空值回退", stringPtr(""), time.Minute, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withEnv(t, EnvAdminAuthFailLimit, nil)
			withEnv(t, EnvAdminAuthFailWindow, tc.value)
			logs := captureSlog(t)

			got := LoadAuthRateLimitConfig().Window
			if got != tc.want {
				t.Fatalf("Window = %v, want %v", got, tc.want)
			}
			output := logs.String()
			if tc.wantInvalid {
				if !strings.Contains(output, EnvAdminAuthFailWindow) {
					t.Errorf("错误日志缺少变量名：%q", output)
				}
				if tc.value != nil && !strings.Contains(output, *tc.value) {
					t.Errorf("错误日志缺少原始值：%q", output)
				}
				if !strings.Contains(output, "effective=1m0s") {
					t.Errorf("错误日志缺少生效值：%q", output)
				}
			} else if output != "" {
				t.Errorf("合法配置不应记录错误日志：%q", output)
			}
		})
	}
}

func TestAuthFailureLimiter_SlidingWindow(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	clock := newFakeLimiterClock(base)
	limiter := newAuthFailureLimiter(3, time.Minute, clock.Now)

	limiter.recordFailure("203.0.113.9")
	clock.Advance(10 * time.Second)
	limiter.recordFailure("203.0.113.9")
	clock.Advance(10 * time.Second)
	limiter.recordFailure("203.0.113.9")

	limited, remaining := limiter.tooMany("203.0.113.9")
	if !limited || remaining != 40*time.Second {
		t.Fatalf("tooMany = (%v, %v), want (true, 40s)", limited, remaining)
	}
	clock.Advance(500 * time.Millisecond)
	_, remaining = limiter.tooMany("203.0.113.9")
	if remaining != 39*time.Second+500*time.Millisecond {
		t.Fatalf("remaining = %v, want 39.5s", remaining)
	}
	clock.Advance(39 * time.Second)
	_, remaining = limiter.tooMany("203.0.113.9")
	if remaining != 500*time.Millisecond {
		t.Fatalf("remaining = %v, want 500ms", remaining)
	}

	// 窗口边界：第一次失败恰好满 60 秒后退出窗口，不再超限。
	clock.Advance(500 * time.Millisecond)
	if limited, _ := limiter.tooMany("203.0.113.9"); limited {
		t.Fatal("failure at exact window boundary should expire")
	}

	// 任意滚动窗口：剩余两次失败在 10s 与 20s，60s 时再记一次后，
	// 65s 仍超限（最早 10s 的失败在 70s 才退出）。
	limiter.recordFailure("203.0.113.9")
	clock.Advance(5 * time.Second)
	limited, remaining = limiter.tooMany("203.0.113.9")
	if !limited || remaining != 5*time.Second {
		t.Fatalf("rolling window = (%v, %v), want (true, 5s)", limited, remaining)
	}
	clock.Advance(5 * time.Second)
	if limited, _ := limiter.tooMany("203.0.113.9"); limited {
		t.Fatal("10s failure should expire at 70s")
	}
}

func TestAuthFailureLimiter_LimitOneAndDisabled(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	clock := newFakeLimiterClock(base)
	limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
	limiter.recordFailure("ip")
	if limited, remaining := limiter.tooMany("ip"); !limited || remaining != time.Minute {
		t.Fatalf("tooMany = (%v, %v), want (true, 1m)", limited, remaining)
	}
	clock.Advance(time.Minute)
	if limited, _ := limiter.tooMany("ip"); limited {
		t.Fatal("entry should expire after window")
	}

	disabled := newAuthFailureLimiter(0, time.Minute, clock.Now)
	for range 5 {
		disabled.recordFailure("ip")
	}
	if limited, _ := disabled.tooMany("ip"); limited {
		t.Fatal("limit=0 must not limit")
	}
	if len(disabled.entries) != 0 {
		t.Fatalf("limit=0 should not store entries: %d", len(disabled.entries))
	}
}

func TestAuthFailureLimiter_CapacityAndLRU(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	t.Run("过期清理优先于 LRU 淘汰", func(t *testing.T) {
		clock := newFakeLimiterClock(base)
		limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
		limiter.maxEntries = 2

		limiter.recordFailure("a")
		clock.Advance(2 * time.Minute)
		limiter.recordFailure("b")
		limiter.recordFailure("c")

		if _, ok := limiter.entries["a"]; ok {
			t.Fatal("expired entry a should be removed")
		}
		if _, ok := limiter.entries["b"]; !ok {
			t.Fatal("valid entry b should be kept")
		}
		if _, ok := limiter.entries["c"]; !ok {
			t.Fatal("new entry c should be kept")
		}
		if len(limiter.entries) != 2 {
			t.Fatalf("entries = %d, want 2", len(limiter.entries))
		}
	})

	t.Run("按最久未见淘汰", func(t *testing.T) {
		clock := newFakeLimiterClock(base)
		limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
		limiter.maxEntries = 2

		limiter.recordFailure("a")
		clock.Advance(time.Second)
		limiter.recordFailure("b")
		clock.Advance(time.Second)
		// 访问 a，使 b 成为最久未见的身份。
		_, _ = limiter.tooMany("a")
		clock.Advance(time.Second)
		limiter.recordFailure("c")

		if _, ok := limiter.entries["b"]; ok {
			t.Fatal("least recently seen entry b should be evicted")
		}
		if _, ok := limiter.entries["a"]; !ok {
			t.Fatal("recently seen entry a should be kept")
		}
		if _, ok := limiter.entries["c"]; !ok {
			t.Fatal("new entry c should be kept")
		}
		if len(limiter.entries) != 2 {
			t.Fatalf("entries = %d, want 2", len(limiter.entries))
		}
	})
}

func TestAuthFailureLimiter_Concurrent(t *testing.T) {
	limiter := newAuthFailureLimiter(50, time.Minute, time.Now)
	limiter.maxEntries = 16

	var wg sync.WaitGroup
	for worker := range 16 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 100 {
				identity := fmt.Sprintf("id-%d", (worker+i)%64)
				limiter.recordFailure(identity)
				_, _ = limiter.tooMany(identity)
			}
		}(worker)
	}
	wg.Wait()

	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if len(limiter.entries) > limiter.maxEntries {
		t.Fatalf("entries = %d, want <= %d", len(limiter.entries), limiter.maxEntries)
	}
}

func newRateLimitTestRouter(limitMiddleware gin.HandlerFunc, token string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(Cors())
	api := router.Group("/api", limitMiddleware, Auth(token))
	api.GET("/ok", func(c *gin.Context) {
		common.Success(c, "ok")
	})
	api.GET("/handler401", func(c *gin.Context) {
		common.ErrorWithHttpStatus(c, http.StatusUnauthorized, http.StatusUnauthorized, "handler denied")
		c.Abort()
	})
	api.GET("/boom", func(c *gin.Context) {
		common.ErrorWithHttpStatus(c, http.StatusInternalServerError, http.StatusInternalServerError, "boom")
		c.Abort()
	})
	return router
}

func doRateLimitRequest(router *gin.Engine, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestAdminAuthRateLimit_ThresholdAndRecovery(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	clock := newFakeLimiterClock(base)
	limiter := newAuthFailureLimiter(10, time.Minute, clock.Now)
	router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")

	wrong := map[string]string{"Authorization": "Bearer wrong-token"}
	for i := range 10 {
		rec := doRateLimitRequest(router, "/api/ok", wrong)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, rec.Code)
		}
	}
	rec := doRateLimitRequest(router, "/api/ok", wrong)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt: status = %d, want 429", rec.Code)
	}
	if body := decodeResponse(t, rec); body.Code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt body code = %d, want 429", body.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}

	// 超限后缺少凭据的请求仍进入 Auth，不被预检查拦截。
	rec = doRateLimitRequest(router, "/api/ok", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing credential after limit: status = %d, want 401", rec.Code)
	}
	if body := decodeResponse(t, rec); body.Message != "Authorization header is missing" {
		t.Fatalf("missing credential message = %q", body.Message)
	}

	// 窗口结束后恢复。
	clock.Advance(time.Minute)
	rec = doRateLimitRequest(router, "/api/ok", map[string]string{"Authorization": "Bearer admin-token"})
	if rec.Code != http.StatusOK {
		t.Fatalf("after window: status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestAdminAuthRateLimit_ExportedDefaultIntegration(t *testing.T) {
	router := newRateLimitTestRouter(AdminAuthRateLimit(10, time.Minute), "admin-token")
	wrong := map[string]string{"Authorization": "Bearer wrong-token"}
	for i := range 10 {
		if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, rec.Code)
		}
	}
	if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt: status = %d, want 429", rec.Code)
	}
}

func TestAdminAuthRateLimit_Disabled(t *testing.T) {
	router := newRateLimitTestRouter(AdminAuthRateLimit(0, time.Minute), "admin-token")
	wrong := map[string]string{"Authorization": "Bearer wrong-token"}
	for i := range 25 {
		if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want 401", i+1, rec.Code)
		}
	}
	rec := doRateLimitRequest(router, "/api/ok", map[string]string{"Authorization": "Bearer admin-token"})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token with limit=0: status = %d, want 200", rec.Code)
	}
}

func TestAdminAuthRateLimit_OnlyCountsFailedNonEmptyCredential(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		headers map[string]string
	}{
		{"缺失 Authorization 头", "/api/ok", nil},
		{"非 Bearer 方案", "/api/ok", map[string]string{"Authorization": "Basic YWRtaW4="}},
		{"空 Bearer 凭据", "/api/ok", map[string]string{"Authorization": "Bearer "}},
		{"处理器自身 401", "/api/handler401", map[string]string{"Authorization": "Bearer admin-token"}},
		{"处理器 5xx", "/api/boom", map[string]string{"Authorization": "Bearer admin-token"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
			limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
			router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")

			for range 3 {
				doRateLimitRequest(router, tc.path, tc.headers)
			}
			wrong := map[string]string{"Authorization": "Bearer wrong-token"}
			if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusUnauthorized {
				t.Fatalf("first wrong credential: status = %d, want 401 (should not be pre-limited)", rec.Code)
			}
			if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusTooManyRequests {
				t.Fatalf("second wrong credential: status = %d, want 429", rec.Code)
			}
		})
	}
}

func TestAdminAuthRateLimit_SuccessDoesNotReset(t *testing.T) {
	clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
	limiter := newAuthFailureLimiter(2, time.Minute, clock.Now)
	router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")
	wrong := map[string]string{"Authorization": "Bearer wrong-token"}
	right := map[string]string{"Authorization": "Bearer admin-token"}

	if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusUnauthorized {
		t.Fatalf("failure 1: status = %d", rec.Code)
	}
	if rec := doRateLimitRequest(router, "/api/ok", right); rec.Code != http.StatusOK {
		t.Fatalf("success: status = %d", rec.Code)
	}
	if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusUnauthorized {
		t.Fatalf("failure 2: status = %d", rec.Code)
	}
	// 已达上限：即使携带正确凭据，预检查也直接 429，不进入认证。
	if rec := doRateLimitRequest(router, "/api/ok", right); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("valid credential after limit: status = %d, want 429", rec.Code)
	}
}

func TestAdminAuthRateLimit_429HeadersAndCORS(t *testing.T) {
	clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
	limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
	router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")
	headers := map[string]string{
		"Authorization": "Bearer wrong-token",
		"Origin":        "https://console.example.com",
	}
	if rec := doRateLimitRequest(router, "/api/ok", headers); rec.Code != http.StatusUnauthorized {
		t.Fatalf("first failure: status = %d", rec.Code)
	}
	clock.Advance(25 * time.Second)

	rec := doRateLimitRequest(router, "/api/ok", headers)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	var body common.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Code != http.StatusTooManyRequests {
		t.Fatalf("body code = %d, want 429", body.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "35" {
		t.Fatalf("Retry-After = %q, want 35", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" && got != "https://console.example.com" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want CORS header on 429", got)
	}
}

func TestAdminAuthRateLimit_RetryAfterMinimumOneSecond(t *testing.T) {
	clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
	limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
	router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")
	headers := map[string]string{"Authorization": "Bearer wrong-token"}
	if rec := doRateLimitRequest(router, "/api/ok", headers); rec.Code != http.StatusUnauthorized {
		t.Fatalf("first failure: status = %d", rec.Code)
	}
	clock.Advance(59*time.Second + 900*time.Millisecond)
	rec := doRateLimitRequest(router, "/api/ok", headers)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q, want 1", got)
	}
}

func TestAdminAuthRateLimit_UsesNormalizedClientIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(DefaultTrustedProxies()); err != nil {
		t.Fatalf("SetTrustedProxies: %v", err)
	}
	clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
	limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
	router.GET("/api/fail", adminAuthRateLimitMiddleware(limiter), func(c *gin.Context) {
		markAuthFailure(c)
		common.ErrorWithHttpStatus(c, http.StatusUnauthorized, http.StatusUnauthorized, "bad")
	})

	request := func(xff string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/fail", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer wrong-token")
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	if rec := request("2001:db8:1:2::1"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("first IPv6 failure: status = %d", rec.Code)
	}
	// 同一 /64 内的不同地址共享限流桶。
	if rec := request("2001:db8:1:2::ffff"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("same /64: status = %d, want 429", rec.Code)
	}
	// 不同 IPv4 不受影响。
	if rec := request("198.51.100.1"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("different IPv4: status = %d, want 401", rec.Code)
	}
	// 同一 IPv4-mapped 地址与 IPv4 共享限流桶。
	if rec := request("::ffff:198.51.100.1"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("IPv4-mapped IPv4: status = %d, want 429", rec.Code)
	}
}

func TestAdminAuthRateLimit_DedicatedHeaderCounting(t *testing.T) {
	t.Run("错误的非空专用头计数", func(t *testing.T) {
		clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
		limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
		router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")
		headers := map[string]string{AdminTokenHeader: "wrong"}

		if rec := doRateLimitRequest(router, "/api/ok", headers); rec.Code != http.StatusUnauthorized {
			t.Fatalf("first dedicated failure: status = %d, want 401", rec.Code)
		}
		rec := doRateLimitRequest(router, "/api/ok", headers)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("second dedicated failure: status = %d, want 429", rec.Code)
		}
		if got := rec.Header().Get("Retry-After"); got != "60" {
			t.Fatalf("Retry-After = %q, want 60", got)
		}
	})

	t.Run("空专用头不计数", func(t *testing.T) {
		clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
		limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
		router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")
		emptyDedicated := map[string]string{AdminTokenHeader: "", "Authorization": "Bearer admin-token"}
		for range 3 {
			if rec := doRateLimitRequest(router, "/api/ok", emptyDedicated); rec.Code != http.StatusUnauthorized {
				t.Fatalf("empty dedicated: status = %d, want 401", rec.Code)
			}
		}
		wrong := map[string]string{AdminTokenHeader: "wrong"}
		if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusUnauthorized {
			t.Fatalf("first wrong dedicated after empty: status = %d, want 401", rec.Code)
		}
		if rec := doRateLimitRequest(router, "/api/ok", wrong); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("second wrong dedicated: status = %d, want 429", rec.Code)
		}
	})

	t.Run("错误专用头即使 Bearer 正确也计数", func(t *testing.T) {
		clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
		limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
		router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")
		headers := map[string]string{AdminTokenHeader: "wrong", "Authorization": "Bearer admin-token"}
		if rec := doRateLimitRequest(router, "/api/ok", headers); rec.Code != http.StatusUnauthorized {
			t.Fatalf("first failure: status = %d, want 401", rec.Code)
		}
		if rec := doRateLimitRequest(router, "/api/ok", headers); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("second failure: status = %d, want 429", rec.Code)
		}
	})

	t.Run("超限后非空专用头预检查直接 429 空专用头仍进入认证", func(t *testing.T) {
		clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
		limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
		router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")
		if rec := doRateLimitRequest(router, "/api/ok", map[string]string{AdminTokenHeader: "wrong"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("first failure: status = %d, want 401", rec.Code)
		}
		if rec := doRateLimitRequest(router, "/api/ok", map[string]string{AdminTokenHeader: "admin-token"}); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("correct dedicated after limit: status = %d, want 429", rec.Code)
		}
		rec := doRateLimitRequest(router, "/api/ok", map[string]string{AdminTokenHeader: ""})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("empty dedicated after limit: status = %d, want 401 (auth reached)", rec.Code)
		}
		if body := decodeResponse(t, rec); body.Message != "Invalid token" {
			t.Fatalf("empty dedicated message = %q, want Invalid token", body.Message)
		}
	})

	t.Run("多个同名专用头含非空值时计入限流且超限返回 429", func(t *testing.T) {
		doMulti := func(router *gin.Engine, values []string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/api/ok", nil)
			req.RemoteAddr = "198.51.100.77:12345"
			for _, v := range values {
				req.Header.Add(AdminTokenHeader, v)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
		limiter := newAuthFailureLimiter(1, time.Minute, clock.Now)
		router := newRateLimitTestRouter(adminAuthRateLimitMiddleware(limiter), "admin-token")

		if rec := doMulti(router, []string{"", "wrong"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("first duplicate header: status = %d, want 401", rec.Code)
		}
		if rec := doMulti(router, []string{"", "wrong"}); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("second duplicate header: status = %d, want 429", rec.Code)
		}
		if rec := doMulti(router, []string{"admin-token", "wrong"}); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("duplicate with valid first after limit: status = %d, want 429", rec.Code)
		}
	})
}

func TestAuthFailureLimiter_CapsFailuresAtLimit(t *testing.T) {
	clock := newFakeLimiterClock(time.Unix(1_700_000_000, 0))
	limiter := newAuthFailureLimiter(3, time.Minute, clock.Now)

	for range 20 {
		limiter.recordFailure("198.51.100.99")
	}
	limiter.mu.Lock()
	gotLen := len(limiter.entries["198.51.100.99"].failures)
	limiter.mu.Unlock()
	if gotLen != 3 {
		t.Fatalf("len(failures) = %d, want capped at limit 3", gotLen)
	}
}
