package middleware

import (
	"testing"

	"github.com/atopos31/llmio/models"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func prepareBenchmarkDB(b *testing.B) {
	b.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		b.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&models.AuthKey{}); err != nil {
		b.Fatalf("migrate: %v", err)
	}
	models.DB = db
	b.Cleanup(func() { models.DB = nil })
}

func BenchmarkCheckAuthKey_AdminTokenAllowed(b *testing.B) {
	prepareBenchmarkDB(b)
	config := allowInference("admin-token")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c, _ := authTestContext(nil)
		checkAuthKey(c, "admin-token", config)
	}
}

func BenchmarkCheckAuthKey_AdminTokenRejectedWhenDisabled(b *testing.B) {
	prepareBenchmarkDB(b)
	config := disallowInference("admin-token")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c, _ := authTestContext(nil)
		checkAuthKey(c, "admin-token", config)
	}
}

func BenchmarkCheckAuthKey_InvalidKeyRejected(b *testing.B) {
	prepareBenchmarkDB(b)
	config := allowInference("admin-token")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c, _ := authTestContext(nil)
		checkAuthKey(c, "invalid-token", config)
	}
}
