package middleware

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
)

// captureSlog 把默认 slog 输出重定向到内存缓冲，测试结束后恢复。
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previous)
	})
	return &buf
}

// withEnv 设置或取消一个环境变量，测试结束后恢复原值。
func withEnv(t *testing.T, key string, value *string) {
	t.Helper()
	previous, ok := os.LookupEnv(key)
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, previous)
		} else {
			_ = os.Unsetenv(key)
		}
	})
	if value == nil {
		_ = os.Unsetenv(key)
		return
	}
	_ = os.Setenv(key, *value)
}

func stringPtr(s string) *string {
	return &s
}

func TestLoadAllowAdminTokenInference(t *testing.T) {
	cases := []struct {
		name        string
		value       *string
		want        bool
		wantInvalid bool
	}{
		{"未设置时默认开启", nil, true, false},
		{"true", stringPtr("true"), true, false},
		{"1", stringPtr("1"), true, false},
		{"TRUE 按合法布尔值解析", stringPtr("TRUE"), true, false},
		{"false", stringPtr("false"), false, false},
		{"0", stringPtr("0"), false, false},
		{"显式空值按关闭并记录错误", stringPtr(""), false, true},
		{"无法解析的值按关闭并记录错误", stringPtr("yes"), false, true},
		{"误填敏感值不回显原文", stringPtr("secret-token-value"), false, true},
		{"数字 2 无法解析", stringPtr("2"), false, true},
		{"空白无法解析", stringPtr(" "), false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withEnv(t, EnvAllowAdminTokenInference, tc.value)
			logs := captureSlog(t)

			got := LoadAllowAdminTokenInference()
			if got != tc.want {
				t.Fatalf("LoadAllowAdminTokenInference() = %v, want %v", got, tc.want)
			}

			output := logs.String()
			if tc.wantInvalid {
				if !strings.Contains(output, EnvAllowAdminTokenInference) {
					t.Errorf("错误日志缺少变量名：%q", output)
				}
				if tc.value != nil && len(*tc.value) > 1 && strings.Contains(output, *tc.value) {
					t.Errorf("错误日志不应回显原始值 %q：%q", *tc.value, output)
				}
				if strings.Contains(output, "value=") || strings.Contains(output, "error=") {
					t.Errorf("错误日志不应包含原始值或 ParseBool 原文 error：%q", output)
				}
				if !strings.Contains(output, "effective=false") {
					t.Errorf("错误日志缺少生效值：%q", output)
				}
				if !strings.Contains(output, "value_length=") {
					t.Errorf("错误日志缺少长度字段：%q", output)
				}
			} else if output != "" {
				t.Errorf("合法配置不应记录错误日志：%q", output)
			}
		})
	}
}
