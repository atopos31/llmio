package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestLoadTrustedProxies(t *testing.T) {
	defaults := []string{"127.0.0.1/32", "::1/128"}
	cases := []struct {
		name        string
		value       *string
		want        []string
		wantInvalid bool
	}{
		{"未设置使用回环默认", nil, defaults, false},
		{"显式空值使用回环默认", stringPtr(""), defaults, false},
		{"空白使用回环默认", stringPtr("  "), defaults, false},
		{"none 不信任任何代理", stringPtr("none"), nil, false},
		{"NONE 大小写不敏感", stringPtr("NONE"), nil, false},
		{"单个 IP", stringPtr("127.0.0.1"), []string{"127.0.0.1"}, false},
		{"多个 CIDR 与 IP", stringPtr("10.0.0.0/8, 192.168.1.0/24, 203.0.113.5"), []string{"10.0.0.0/8", "192.168.1.0/24", "203.0.113.5"}, false},
		{"IPv6 CIDR", stringPtr("::1/128, 2001:db8::/32"), []string{"::1/128", "2001:db8::/32"}, false},
		{"拒绝全部 IPv4", stringPtr("0.0.0.0/0"), defaults, true},
		{"拒绝全部 IPv6", stringPtr("::/0"), defaults, true},
		{"拒绝 IPv4-mapped 全地址 CIDR", stringPtr("::ffff:0.0.0.0/96"), defaults, true},
		{"拒绝更宽的 IPv4-mapped CIDR", stringPtr("::ffff:0.0.0.0/80"), defaults, true},
		{"允许窄范围 IPv4-mapped CIDR", stringPtr("::ffff:127.0.0.0/104"), []string{"::ffff:127.0.0.0/104"}, false},
		{"混合列表中出现全部网段时整体回退", stringPtr("10.0.0.0/8, 0.0.0.0/0"), defaults, true},
		{"非法 IP 回退", stringPtr("not-an-ip"), defaults, true},
		{"非法 CIDR 回退", stringPtr("10.0.0.0/33"), defaults, true},
		{"空条目回退", stringPtr("10.0.0.0/8,"), defaults, true},
		{"混合列表中出现非法条目时整体回退", stringPtr("10.0.0.0/8, bad"), defaults, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withEnv(t, EnvTrustedProxies, tc.value)
			logs := captureSlog(t)

			got := LoadTrustedProxies()
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("LoadTrustedProxies() = %#v, want %#v", got, tc.want)
			}
			output := logs.String()
			if tc.wantInvalid {
				if !strings.Contains(output, EnvTrustedProxies) {
					t.Errorf("错误日志缺少变量名：%q", output)
				}
				if tc.value != nil && !strings.Contains(output, *tc.value) {
					t.Errorf("错误日志缺少原始值：%q", output)
				}
				if !strings.Contains(output, "effective=127.0.0.1/32,::1/128") {
					t.Errorf("错误日志缺少生效值：%q", output)
				}
			} else if output != "" {
				t.Errorf("合法配置不应记录错误日志：%q", output)
			}
		})
	}
}

func TestClientIdentity(t *testing.T) {
	cases := []struct {
		ip   string
		want string
	}{
		{"203.0.113.9", "203.0.113.9"},
		{"198.51.100.7", "198.51.100.7"},
		{" 203.0.113.9 ", "203.0.113.9"},
		{"2001:db8:1:2:3:4:5:6", "2001:db8:1:2::/64"},
		{"2001:db8:1:2::1", "2001:db8:1:2::/64"},
		{"fe80::1%eth0", "fe80::/64"},
		{"::ffff:198.51.100.7", "198.51.100.7"},
		{"::ffff:c633:6407", "198.51.100.7"},
		{"not-an-ip", "unknown"},
		{"", "unknown"},
	}
	for _, tc := range cases {
		if got := ClientIdentity(tc.ip); got != tc.want {
			t.Errorf("ClientIdentity(%q) = %q, want %q", tc.ip, got, tc.want)
		}
	}
}

func TestClientIPWithTrustedProxies(t *testing.T) {
	cases := []struct {
		name       string
		proxies    []string
		remoteAddr string
		headers    map[string][]string
		wantIP     string
		wantXFF    string
	}{
		{
			name:       "默认信任回环并读取 XFF",
			proxies:    DefaultTrustedProxies(),
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"198.51.100.7"}},
			wantIP:     "198.51.100.7",
			wantXFF:    "198.51.100.7",
		},
		{
			name:       "默认信任 IPv6 回环",
			proxies:    DefaultTrustedProxies(),
			remoteAddr: "[::1]:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"198.51.100.7"}},
			wantIP:     "198.51.100.7",
			wantXFF:    "198.51.100.7",
		},
		{
			name:       "直连公网伪造 XFF 不被信任",
			proxies:    DefaultTrustedProxies(),
			remoteAddr: "203.0.113.9:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"198.51.100.7"}},
			wantIP:     "203.0.113.9",
			wantXFF:    "198.51.100.7",
		},
		{
			name:       "none 完全不信任代理",
			proxies:    nil,
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"198.51.100.7"}},
			wantIP:     "127.0.0.1",
			wantXFF:    "198.51.100.7",
		},
		{
			name:       "多级代理取第一个不受信地址",
			proxies:    []string{"10.0.0.0/8"},
			remoteAddr: "10.0.0.1:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"198.51.100.7, 10.0.0.2"}},
			wantIP:     "198.51.100.7",
			wantXFF:    "198.51.100.7, 10.0.0.2",
		},
		{
			name:       "多级代理最右侧地址不受信时取最右侧",
			proxies:    []string{"10.0.0.0/8"},
			remoteAddr: "10.0.0.1:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"198.51.100.7, 203.0.113.9"}},
			wantIP:     "203.0.113.9",
			wantXFF:    "198.51.100.7, 203.0.113.9",
		},
		{
			name:       "多行 XFF 合并后按信任链解析",
			proxies:    DefaultTrustedProxies(),
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"198.51.100.7", "127.0.0.1"}},
			wantIP:     "198.51.100.7",
			wantXFF:    "198.51.100.7, 127.0.0.1",
		},
		{
			name:       "X-Real-IP 作为回退",
			proxies:    DefaultTrustedProxies(),
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string][]string{"X-Real-IP": {"198.51.100.7"}},
			wantIP:     "198.51.100.7",
		},
		{
			name:       "XFF 非法时回退 X-Real-IP",
			proxies:    DefaultTrustedProxies(),
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string][]string{"X-Forwarded-For": {"not-an-ip"}, "X-Real-IP": {"198.51.100.7"}},
			wantIP:     "198.51.100.7",
			wantXFF:    "not-an-ip",
		},
		{
			name:       "多行 X-Real-IP 合并后解析",
			proxies:    DefaultTrustedProxies(),
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string][]string{"X-Real-IP": {"198.51.100.7", "127.0.0.1"}},
			wantIP:     "198.51.100.7",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			router := gin.New()
			router.Use(MergeClientIPHeaders())
			if err := router.SetTrustedProxies(tc.proxies); err != nil {
				t.Fatalf("SetTrustedProxies: %v", err)
			}
			router.GET("/ip", func(c *gin.Context) {
				c.JSON(http.StatusOK, gin.H{
					"ip":  c.ClientIP(),
					"xff": c.Request.Header.Values("X-Forwarded-For"),
					"xri": c.Request.Header.Values("X-Real-IP"),
				})
			})

			req := httptest.NewRequest(http.MethodGet, "/ip", nil)
			req.RemoteAddr = tc.remoteAddr
			for name, values := range tc.headers {
				for _, value := range values {
					req.Header.Add(name, value)
				}
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			var body struct {
				IP  string   `json:"ip"`
				XFF []string `json:"xff"`
				XRI []string `json:"xri"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if body.IP != tc.wantIP {
				t.Fatalf("ClientIP() = %q, want %q", body.IP, tc.wantIP)
			}
			if tc.wantXFF != "" {
				if len(body.XFF) != 1 || body.XFF[0] != tc.wantXFF {
					t.Fatalf("merged X-Forwarded-For = %#v, want single %q", body.XFF, tc.wantXFF)
				}
			}
			if _, hasXRI := tc.headers["X-Real-IP"]; hasXRI && len(tc.headers["X-Real-IP"]) > 1 {
				wantXRI := strings.Join(tc.headers["X-Real-IP"], ", ")
				if len(body.XRI) != 1 || body.XRI[0] != wantXRI {
					t.Fatalf("merged X-Real-IP = %#v, want single %q", body.XRI, wantXRI)
				}
			}
		})
	}
}
