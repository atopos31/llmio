package providers

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAnthropicBuildCountTokensReqStripsSensitiveHeaders(t *testing.T) {
	a := &Anthropic{
		BaseURL: "https://api.example.invalid/v1",
		APIKey:  "upstream-key",
		Version: "2023-06-01",
	}

	incoming := http.Header{}
	incoming.Set("Authorization", "Bearer client-auth-key")
	incoming.Set("X-Api-Key", "client-x-api-key")
	incoming.Set("X-Goog-Api-Key", "client-goog-key")
	incoming.Set("X-LLMIO-Admin-Token", "console-admin-secret")
	incoming.Set("Accept-Encoding", "gzip")
	incoming.Set("X-Trace", "keep-me")

	req, err := a.BuildCountTokensReq(context.Background(), incoming, strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("BuildCountTokensReq() error = %v", err)
	}

	for _, name := range []string{"Authorization", "X-Goog-Api-Key", "X-LLMIO-Admin-Token", "Accept-Encoding"} {
		if got := req.Header.Get(name); got != "" {
			t.Errorf("req.Header[%s] = %q, want empty", name, got)
		}
	}
	if got := req.Header.Get("X-Api-Key"); got != "upstream-key" {
		t.Errorf("req.Header[X-Api-Key] = %q, want upstream-key", got)
	}
	if got := req.Header.Get("X-Trace"); got != "keep-me" {
		t.Errorf("req.Header[X-Trace] = %q, want keep-me", got)
	}
	// 调用方的原始 Header 不应被修改
	if got := incoming.Get("X-LLMIO-Admin-Token"); got != "console-admin-secret" {
		t.Errorf("incoming Header was mutated: X-LLMIO-Admin-Token = %q", got)
	}
}
