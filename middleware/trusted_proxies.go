package middleware

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

// EnvTrustedProxies 指定可信任的反向代理地址（逗号分隔的 IP 或 CIDR）。
const EnvTrustedProxies = "LLMIO_TRUSTED_PROXIES"

var defaultTrustedProxies = []string{"127.0.0.1/32", "::1/128"}

// DefaultTrustedProxies 返回默认仅信任回环地址的副本。
func DefaultTrustedProxies() []string {
	return append([]string(nil), defaultTrustedProxies...)
}

// LoadTrustedProxies 在启动时读取一次 LLMIO_TRUSTED_PROXIES。
//
//   - 未设置或显式空值：只信任回环地址 127.0.0.1/32 与 ::1/128；
//   - none：不信任任何代理（返回 nil）；
//   - 拒绝 0.0.0.0/0、::/0 等所有地址网段；
//   - 任一条目非法时整组回退回环默认，并记录 Error 日志。
func LoadTrustedProxies() []string {
	raw, ok := os.LookupEnv(EnvTrustedProxies)
	if !ok || strings.TrimSpace(raw) == "" {
		return DefaultTrustedProxies()
	}
	if strings.EqualFold(strings.TrimSpace(raw), "none") {
		return nil
	}

	proxies := make([]string, 0, 4)
	for _, entry := range strings.Split(raw, ",") {
		proxy := strings.TrimSpace(entry)
		if proxy == "" {
			return invalidTrustedProxies(raw, "empty entry")
		}
		if strings.Contains(proxy, "/") {
			prefix, err := netip.ParsePrefix(proxy)
			if err != nil {
				return invalidTrustedProxies(raw, "invalid CIDR: "+proxy)
			}
			ones := prefix.Bits()
			// 拒绝 0.0.0.0/0、::/0 以及等效于全 IPv4 的 IPv4-mapped IPv6 CIDR（如 ::ffff:0.0.0.0/96）。
			if ones == 0 || (prefix.Addr().Is4In6() && ones <= 96) {
				return invalidTrustedProxies(raw, "all-address CIDR is not allowed: "+proxy)
			}
		} else if net.ParseIP(proxy) == nil {
			return invalidTrustedProxies(raw, "invalid IP: "+proxy)
		}
		proxies = append(proxies, proxy)
	}
	return proxies
}

func invalidTrustedProxies(raw, reason string) []string {
	proxies := DefaultTrustedProxies()
	slog.Error("invalid trusted proxies configuration, falling back to loopback only",
		"variable", EnvTrustedProxies,
		"value", raw,
		"reason", reason,
		"effective", strings.Join(proxies, ","))
	return proxies
}

// FormatTrustedProxies 把生效的代理列表格式化为启动日志里的字符串。
func FormatTrustedProxies(proxies []string) string {
	if len(proxies) == 0 {
		return "none"
	}
	return strings.Join(proxies, ",")
}

// MergeClientIPHeaders 把多行 X-Forwarded-For 与 X-Real-IP 合并成单行。
//
// Gin 的 ClientIP 只读取每个头的第一个值；客户端或中间代理重复发送同名头时，
// 后续行的地址会被忽略。在 Logger、Recovery 之前合并，保证访问日志、ChatLog
// 与限流使用同一份客户端 IP。
func MergeClientIPHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		mergeHeaderValues(c.Request.Header, "X-Forwarded-For")
		mergeHeaderValues(c.Request.Header, "X-Real-IP")
		c.Next()
	}
}

func mergeHeaderValues(header http.Header, name string) {
	values := header.Values(name)
	if len(values) <= 1 {
		return
	}
	merged := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		merged = append(merged, value)
	}
	if len(merged) == 0 {
		header.Del(name)
		return
	}
	header.Set(name, strings.Join(merged, ", "))
}

// ClientIdentity 把解析后的客户端 IP 归一化为限流桶标识。
//
// IPv4 按单地址；IPv4-mapped IPv6 还原为 IPv4；IPv6 去掉 zone 后按 /64 归一化。
// 无法解析的地址归入 unknown，不跳过限流。
func ClientIdentity(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "unknown"
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	addr = addr.WithZone("")
	prefix, err := addr.Prefix(64)
	if err != nil {
		return addr.String()
	}
	return prefix.String()
}
