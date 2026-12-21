package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atopos31/llmio/common"
	"github.com/gin-gonic/gin"
)

func TestAPIAdminTokenHeader(t *testing.T) {
	const token = "console-admin-token"
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/ok", Auth(token), func(c *gin.Context) {
		common.Success(c, "ok")
	})
	router.GET("/inference", AuthOpenAI(AuthConfig{AdminToken: token, AllowAdminTokenInference: true}), func(c *gin.Context) {
		common.Success(c, "ok")
	})

	cases := []struct {
		name       string
		headers    map[string]string
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "专用头正确",
			headers:    map[string]string{AdminTokenHeader: token},
			wantStatus: http.StatusOK,
		},
		{
			name:       "专用头正确且 Bearer 错误时只认专用头",
			headers:    map[string]string{AdminTokenHeader: token, "Authorization": "Bearer wrong"},
			wantStatus: http.StatusOK,
		},
		{
			name:       "专用头错误且 Bearer 正确时不回落 Bearer",
			headers:    map[string]string{AdminTokenHeader: "wrong", "Authorization": "Bearer " + token},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Invalid token",
		},
		{
			name:       "专用头为空且 Bearer 正确时不回落 Bearer",
			headers:    map[string]string{AdminTokenHeader: "", "Authorization": "Bearer " + token},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Invalid token",
		},
		{
			name:       "专用头带 Bearer 前缀视为原始值比较失败",
			headers:    map[string]string{AdminTokenHeader: "Bearer " + token, "Authorization": "Bearer " + token},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Invalid token",
		},
		{
			name:       "无专用头时 Bearer 兼容",
			headers:    map[string]string{"Authorization": "Bearer " + token},
			wantStatus: http.StatusOK,
		},
		{
			name:       "无专用头时 Bearer 错误",
			headers:    map[string]string{"Authorization": "Bearer wrong"},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Invalid token",
		},
		{
			name:       "缺少 Authorization",
			headers:    nil,
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Authorization header is missing",
		},
		{
			name:       "非 Bearer 方案",
			headers:    map[string]string{"Authorization": "Basic YWRtaW4="},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Invalid authorization header",
		},
		{
			name:       "空 Bearer 凭据",
			headers:    map[string]string{"Authorization": "Bearer "},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "Invalid token",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/ok", nil)
			for name, value := range tc.headers {
				req.Header.Set(name, value)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			wantAuthHeader := `Bearer realm="llmio"`
			if rec.Code == http.StatusUnauthorized {
				if got := rec.Header().Get("WWW-Authenticate"); got != wantAuthHeader {
					t.Fatalf("WWW-Authenticate = %q, want %q", got, wantAuthHeader)
				}
				if body := decodeResponse(t, rec); body.Message != tc.wantMsg {
					t.Fatalf("message = %q, want %q", body.Message, tc.wantMsg)
				}
			} else if got := rec.Header().Get("WWW-Authenticate"); got != "" {
				t.Fatalf("successful response must not set WWW-Authenticate, got %q", got)
			}
		})
	}

	t.Run("推理入口指纹头被忽略且 401 不带 WWW-Authenticate", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/inference", nil)
		req.Header.Set(AdminTokenHeader, token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if got := rec.Header().Get("WWW-Authenticate"); got != "" {
			t.Fatalf("inference 401 must not set WWW-Authenticate, got %q", got)
		}
		if body := decodeResponse(t, rec); body.Message != "Authorization key is missing" {
			t.Fatalf("message = %q, want Authorization key is missing", body.Message)
		}
	})

	t.Run("未配置 TOKEN 时不校验", func(t *testing.T) {
		noAuthRouter := gin.New()
		noAuthRouter.Use(Cors())
		noAuthRouter.GET("/api/ok", Auth(""), func(c *gin.Context) { common.Success(c, "ok") })
		req := httptest.NewRequest(http.MethodGet, "/api/ok", nil)
		req.Header.Set(AdminTokenHeader, "anything")
		rec := httptest.NewRecorder()
		noAuthRouter.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("多个同名专用头一律拒绝且带 WWW-Authenticate", func(t *testing.T) {
		multiCases := []struct {
			name   string
			values []string
		}{
			{name: "合法在前非法在后", values: []string{token, "wrong"}},
			{name: "空值在前非法在后", values: []string{"", "wrong"}},
			{name: "两个相同合法值", values: []string{token, token}},
			{name: "两个空值", values: []string{"", ""}},
		}
		for _, tc := range multiCases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/api/ok", nil)
				for _, v := range tc.values {
					req.Header.Add(AdminTokenHeader, v)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401 (body=%s)", rec.Code, rec.Body.String())
				}
				if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="llmio"` {
					t.Fatalf("WWW-Authenticate = %q, want Bearer realm=\"llmio\"", got)
				}
				if body := decodeResponse(t, rec); body.Message != "Invalid token" {
					t.Fatalf("message = %q, want Invalid token", body.Message)
				}
			})
		}
	})
}

func TestCorsAllowsAdminTokenHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(Cors())
	router.GET("/api/version", Auth("token"), func(c *gin.Context) {
		common.Success(c, "v1")
	})

	t.Run("预检允许专用头且不携带凭据", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/version", nil)
		req.Header.Set("Origin", "https://console.example.com")
		req.Header.Set("Access-Control-Request-Method", "GET")
		req.Header.Set("Access-Control-Request-Headers", "X-LLMIO-Admin-Token, Authorization")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
			t.Fatalf("preflight status = %d", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("Access-Control-Allow-Origin = %q, want *", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("Access-Control-Allow-Credentials = %q, want empty", got)
		}
		allowHeaders := rec.Header().Get("Access-Control-Allow-Headers")
		if !strings.Contains(strings.ToLower(allowHeaders), "x-llmio-admin-token") {
			t.Fatalf("Access-Control-Allow-Headers = %q, missing X-LLMIO-Admin-Token", allowHeaders)
		}
		if !strings.Contains(strings.ToLower(allowHeaders), "authorization") {
			t.Fatalf("Access-Control-Allow-Headers = %q, missing Authorization", allowHeaders)
		}
	})

	t.Run("实际请求带专用头时返回 CORS 头", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/version", nil)
		req.Header.Set("Origin", "https://console.example.com")
		req.Header.Set(AdminTokenHeader, "token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("Access-Control-Allow-Origin = %q, want *", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("Access-Control-Allow-Credentials = %q, want empty", got)
		}
		exposeHeaders := rec.Header().Get("Access-Control-Expose-Headers")
		if !strings.Contains(strings.ToLower(exposeHeaders), "retry-after") {
			t.Fatalf("Access-Control-Expose-Headers = %q, missing Retry-After", exposeHeaders)
		}
	})
}
