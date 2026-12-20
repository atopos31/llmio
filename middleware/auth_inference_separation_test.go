package middleware

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atopos31/llmio/common"
	"github.com/atopos31/llmio/consts"
	"github.com/atopos31/llmio/models"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func authTestContext(headers map[string]string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	c.Request = req
	return c, rec
}

func decodeResponse(t *testing.T, rec *httptest.ResponseRecorder) common.Response {
	t.Helper()
	var body common.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response %q: %v", rec.Body.String(), err)
	}
	return body
}

func assertSameResponse(t *testing.T, a, b *httptest.ResponseRecorder) {
	t.Helper()
	if a.Code != b.Code {
		t.Fatalf("status differs: %d vs %d", a.Code, b.Code)
	}
	if a.Body.String() != b.Body.String() {
		t.Fatalf("body differs: %q vs %q", a.Body.String(), b.Body.String())
	}
	if !reflect.DeepEqual(a.Header(), b.Header()) {
		t.Fatalf("headers differ: %v vs %v", a.Header(), b.Header())
	}
}

func TestCheckAuthKey_DisabledUnifiedRejection(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	expired := time.Now().Add(-time.Hour)
	for _, key := range []models.AuthKey{
		{Name: "valid", Key: "valid-auth-key", Status: new(true), AllowAll: new(true)},
		{Name: "disabled", Key: "disabled-auth-key", Status: new(false), AllowAll: new(true)},
		{Name: "expired", Key: "expired-auth-key", Status: new(true), AllowAll: new(true), ExpiresAt: &expired},
	} {
		if err := db.Create(&key).Error; err != nil {
			t.Fatalf("create auth key: %v", err)
		}
	}

	admin := "console-admin-token"
	config := disallowInference(admin)

	cAdmin, recAdmin := authTestContext(nil)
	checkAuthKey(cAdmin, admin, config)

	cRandom, recRandom := authTestContext(nil)
	checkAuthKey(cRandom, "random-invalid-key", config)

	cDisabled, recDisabled := authTestContext(nil)
	checkAuthKey(cDisabled, "disabled-auth-key", config)

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"admin token": recAdmin,
		"random key":  recRandom,
		"disabled":    recDisabled,
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", name, rec.Code)
		}
		if body := decodeResponse(t, rec); body.Code != http.StatusUnauthorized || body.Message != inferenceAdminTokenRejectedMessage {
			t.Fatalf("%s: body = %+v", name, body)
		}
	}
	assertSameResponse(t, recAdmin, recRandom)
	assertSameResponse(t, recAdmin, recDisabled)

	cExpired, recExpired := authTestContext(nil)
	checkAuthKey(cExpired, "expired-auth-key", config)
	if recExpired.Code != http.StatusUnauthorized {
		t.Fatalf("expired: status = %d, want 401", recExpired.Code)
	}
	if body := decodeResponse(t, recExpired); body.Message != "Token has expired" {
		t.Fatalf("expired: message = %q, want %q", body.Message, "Token has expired")
	}

	cValid, recValid := authTestContext(nil)
	checkAuthKey(cValid, "valid-auth-key", config)
	if cValid.IsAborted() {
		t.Fatalf("valid auth key was rejected: %s", recValid.Body.String())
	}
	if v := cValid.Request.Context().Value(consts.ContextKeyAllowAllModel); v != true {
		t.Fatalf("valid auth key allow_all_model = %v, want true", v)
	}
}

func TestCheckAuthKey_SameValueAuthKeyIsTreatedAsAdminToken(t *testing.T) {
	admin := "shared-admin-token"
	cases := []struct {
		name       string
		allow      bool
		expired    bool
		wantStatus int
		wantAllow  bool
	}{
		{name: "关闭时按管理令牌拒绝", allow: false, wantStatus: http.StatusUnauthorized},
		{name: "开启时按管理令牌放行", allow: true, wantStatus: http.StatusOK, wantAllow: true},
		{name: "关闭时即使 AuthKey 已过期也按管理令牌拒绝", allow: false, expired: true, wantStatus: http.StatusUnauthorized},
		{name: "开启时即使 AuthKey 已过期也按管理令牌放行", allow: true, expired: true, wantStatus: http.StatusOK, wantAllow: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, cleanup := setupTestDB(t)
			defer cleanup()

			authKey := models.AuthKey{
				Name:     "same-value",
				Key:      admin,
				Status:   new(true),
				AllowAll: new(false),
				Models:   []string{"only-this-model"},
			}
			if tc.expired {
				expired := time.Now().Add(-time.Hour)
				authKey.ExpiresAt = &expired
			}
			if err := db.Create(&authKey).Error; err != nil {
				t.Fatalf("create auth key: %v", err)
			}

			config := disallowInference(admin)
			if tc.allow {
				config = allowInference(admin)
			}
			c, rec := authTestContext(nil)
			checkAuthKey(c, admin, config)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusUnauthorized {
				if body := decodeResponse(t, rec); body.Message != inferenceAdminTokenRejectedMessage {
					t.Fatalf("message = %q, want unified message", body.Message)
				}
				return
			}
			if c.IsAborted() {
				t.Fatalf("request aborted: %s", rec.Body.String())
			}
			allowAll := c.Request.Context().Value(consts.ContextKeyAllowAllModel)
			if allowAll != tc.wantAllow {
				t.Fatalf("allow_all_model = %v, want %v", allowAll, tc.wantAllow)
			}
			if c.Request.Context().Value(consts.ContextKeyAuthKeyID) != nil {
				t.Fatal("admin token must not be recorded as an AuthKey")
			}
		})
	}
}

func TestCheckAuthKey_AuthKeyQueryCount(t *testing.T) {
	db, cleanup := setupTestDB(t)
	defer cleanup()

	var queries atomic.Int64
	if err := db.Callback().Query().After("gorm:query").Register("test:count_auth_key_queries", func(*gorm.DB) {
		queries.Add(1)
	}); err != nil {
		t.Fatalf("register query callback: %v", err)
	}

	admin := "admin-token-query-count"
	cases := []struct {
		name     string
		config   AuthConfig
		key      string
		wantRows int64
	}{
		{"关闭时管理令牌查询一次", disallowInference(admin), admin, 1},
		{"关闭时随机无效键查询一次", disallowInference(admin), "random-invalid-key", 1},
		{"开启时管理令牌不查询", allowInference(admin), admin, 0},
		{"开启时随机无效键查询一次", allowInference(admin), "another-random-key", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			queries.Store(0)
			c, _ := authTestContext(nil)
			checkAuthKey(c, tc.key, tc.config)
			if got := queries.Load(); got != tc.wantRows {
				t.Fatalf("AuthKey queries = %d, want %d", got, tc.wantRows)
			}
		})
	}
}

func TestCheckAuthKey_EmptyAdminTokenAllowsWhenInferenceDisabled(t *testing.T) {
	_, cleanup := setupTestDB(t)
	defer cleanup()

	for _, key := range []string{"", "any-key"} {
		c, rec := authTestContext(nil)
		checkAuthKey(c, key, disallowInference(""))
		if c.IsAborted() {
			t.Fatalf("key %q rejected with empty admin token: %s", key, rec.Body.String())
		}
		if v := c.Request.Context().Value(consts.ContextKeyAllowAllModel); v != true {
			t.Fatalf("key %q allow_all_model = %v, want true", key, v)
		}
	}
}

func TestCheckAuthKey_DisabledDatabaseErrorsConsistent(t *testing.T) {
	admin := "admin-token-db-error"
	secret := "random-key-db-error"
	config := disallowInference(admin)

	t.Run("busy", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "busy.db")
		db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(1)"), &gorm.Config{})
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		if err := db.AutoMigrate(&models.AuthKey{}); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		models.DB = db
		defer func() { models.DB = nil }()
		if sqlDB, err := db.DB(); err == nil {
			defer sqlDB.Close()
		}

		locker, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("open locker: %v", err)
		}
		defer locker.Close()
		if _, err := locker.Exec("BEGIN EXCLUSIVE"); err != nil {
			t.Fatalf("lock: %v", err)
		}
		defer locker.Exec("ROLLBACK")

		cAdmin, recAdmin := authTestContext(nil)
		checkAuthKey(cAdmin, admin, config)
		cRandom, recRandom := authTestContext(nil)
		checkAuthKey(cRandom, secret, config)

		for name, rec := range map[string]*httptest.ResponseRecorder{"admin": recAdmin, "random": recRandom} {
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s: status = %d, want 503", name, rec.Code)
			}
			if rec.Header().Get("Retry-After") != "1" {
				t.Fatalf("%s: Retry-After = %q, want 1", name, rec.Header().Get("Retry-After"))
			}
		}
		assertSameResponse(t, recAdmin, recRandom)
	})

	t.Run("canceled", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "cancel.db")
		db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(1)"), &gorm.Config{})
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		if err := db.AutoMigrate(&models.AuthKey{}); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		models.DB = db
		defer func() { models.DB = nil }()
		if sqlDB, err := db.DB(); err == nil {
			defer sqlDB.Close()
		}

		locker, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("open locker: %v", err)
		}
		defer locker.Close()
		if _, err := locker.Exec("BEGIN EXCLUSIVE"); err != nil {
			t.Fatalf("lock: %v", err)
		}
		defer locker.Exec("ROLLBACK")

		runCanceled := func(key string) *httptest.ResponseRecorder {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			c, rec := authTestContext(nil)
			c.Request = c.Request.WithContext(ctx)
			checkAuthKey(c, key, config)
			return rec
		}
		recAdmin := runCanceled(admin)
		recRandom := runCanceled(secret)

		for name, rec := range map[string]*httptest.ResponseRecorder{"admin": recAdmin, "random": recRandom} {
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s: status = %d, want 503", name, rec.Code)
			}
			if rec.Header().Get("Retry-After") != "1" {
				t.Fatalf("%s: Retry-After = %q, want 1", name, rec.Header().Get("Retry-After"))
			}
		}
		assertSameResponse(t, recAdmin, recRandom)
		// singleflight 内的查询不跟随请求 ctx，等后台查询自然结束后再清理全局 DB。
		time.Sleep(700 * time.Millisecond)
	})

	t.Run("missing table", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing-table.db")
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		if err := db.AutoMigrate(&models.AuthKey{}); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		if err := db.Migrator().DropTable(&models.AuthKey{}); err != nil {
			t.Fatalf("drop table: %v", err)
		}
		models.DB = db
		defer func() { models.DB = nil }()
		if sqlDB, err := db.DB(); err == nil {
			defer sqlDB.Close()
		}
		logs := captureSlog(t)

		cAdmin, recAdmin := authTestContext(nil)
		checkAuthKey(cAdmin, admin, config)
		cRandom, recRandom := authTestContext(nil)
		checkAuthKey(cRandom, secret, config)

		for name, rec := range map[string]*httptest.ResponseRecorder{"admin": recAdmin, "random": recRandom} {
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("%s: status = %d, want 500", name, rec.Code)
			}
		}
		assertSameResponse(t, recAdmin, recRandom)
		if output := logs.String(); strings.Contains(output, admin) || strings.Contains(output, secret) {
			t.Fatalf("logs contain submitted tokens: %q", output)
		}
	})
}

func TestCheckAuthKey_RejectionLogsNeverContainSubmittedTokens(t *testing.T) {
	var gormLogs bytes.Buffer
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: gormlogger.New(log.New(&gormLogs, "", 0), gormlogger.Config{
			SlowThreshold:             time.Second,
			LogLevel:                  gormlogger.Info,
			IgnoreRecordNotFoundError: false,
		}),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&models.AuthKey{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	gormLogs.Reset()
	models.DB = db
	defer func() { models.DB = nil }()
	if sqlDB, err := db.DB(); err == nil {
		defer sqlDB.Close()
	}

	slogLogs := captureSlog(t)
	admin := "secret-admin-token-value"
	invalid := "secret-invalid-token-value"
	config := disallowInference(admin)

	for _, key := range []string{admin, invalid} {
		c, _ := authTestContext(nil)
		checkAuthKey(c, key, config)
	}

	if output := slogLogs.String(); strings.Contains(output, admin) || strings.Contains(output, invalid) {
		t.Fatalf("slog contains submitted tokens: %q", output)
	}
	if gormLogs.Len() != 0 {
		t.Fatalf("auth key lookup wrote GORM logs: %q", gormLogs.String())
	}
}
