package service

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/atopos31/llmio/models"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func captureServiceSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previous)
	})
	return &buf
}

func openAuthWarningTestDB(t *testing.T) (*gorm.DB, *bytes.Buffer) {
	t.Helper()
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
	previous := models.DB
	models.DB = db
	t.Cleanup(func() {
		models.DB = previous
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db, &gormLogs
}

func TestWarnIfAdminTokenRegisteredAsAuthKey(t *testing.T) {
	t.Run("存在同值 AuthKey 时告警且不包含令牌", func(t *testing.T) {
		db, gormLogs := openAuthWarningTestDB(t)
		const adminToken = "startup-warning-secret-token"
		if err := db.Create(&models.AuthKey{
			Name:     "same-value",
			Key:      adminToken,
			Status:   new(true),
			AllowAll: new(true),
		}).Error; err != nil {
			t.Fatalf("create auth key: %v", err)
		}

		logs := captureServiceSlog(t)
		gormLogs.Reset()
		WarnIfAdminTokenRegisteredAsAuthKey(context.Background(), adminToken)

		output := logs.String()
		if !strings.Contains(output, "level=WARN") {
			t.Fatalf("expected WARN log, got %q", output)
		}
		if !strings.Contains(output, "AuthKey") {
			t.Fatalf("expected AuthKey mention in warning, got %q", output)
		}
		if strings.Contains(output, adminToken) {
			t.Fatalf("warning leaked admin token: %q", output)
		}
		if gormLogs.Len() != 0 {
			t.Fatalf("startup check wrote GORM logs: %q", gormLogs.String())
		}
	})

	t.Run("没有同值 AuthKey 时不告警", func(t *testing.T) {
		db, _ := openAuthWarningTestDB(t)
		if err := db.Create(&models.AuthKey{
			Name:     "other",
			Key:      "other-key",
			Status:   new(true),
			AllowAll: new(true),
		}).Error; err != nil {
			t.Fatalf("create auth key: %v", err)
		}

		logs := captureServiceSlog(t)
		WarnIfAdminTokenRegisteredAsAuthKey(context.Background(), "admin-token-not-in-db")
		if output := logs.String(); output != "" {
			t.Fatalf("unexpected log output: %q", output)
		}
	})

	t.Run("检测失败只记录错误日志", func(t *testing.T) {
		db, gormLogs := openAuthWarningTestDB(t)
		if err := db.Migrator().DropTable(&models.AuthKey{}); err != nil {
			t.Fatalf("drop table: %v", err)
		}
		const adminToken = "startup-error-secret-token"

		logs := captureServiceSlog(t)
		gormLogs.Reset()
		WarnIfAdminTokenRegisteredAsAuthKey(context.Background(), adminToken)

		output := logs.String()
		if !strings.Contains(output, "level=ERROR") {
			t.Fatalf("expected ERROR log, got %q", output)
		}
		if strings.Contains(output, adminToken) {
			t.Fatalf("error log leaked admin token: %q", output)
		}
		if gormLogs.Len() != 0 {
			t.Fatalf("startup check wrote GORM logs: %q", gormLogs.String())
		}
	})

	t.Run("空管理令牌直接跳过", func(t *testing.T) {
		_, _ = openAuthWarningTestDB(t)
		logs := captureServiceSlog(t)
		WarnIfAdminTokenRegisteredAsAuthKey(context.Background(), "")
		if output := logs.String(); output != "" {
			t.Fatalf("unexpected log output: %q", output)
		}
	})
}
