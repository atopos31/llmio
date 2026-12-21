package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/atopos31/llmio/models"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func openAuthKeyUpdateTestDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), name)), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.AuthKey{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestFlushKeyUpdatesDoesNotHoldMutexDuringDBWrite(t *testing.T) {
	oldDB := models.DB
	mu.Lock()
	oldKeyUpdateDB := keyUpdateDB
	oldCounts := updateCounts
	updateCounts = make(map[uint]KeyUpdateItem)
	keyUpdateDB = nil
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		models.DB = oldDB
		keyUpdateDB = oldKeyUpdateDB
		updateCounts = oldCounts
		mu.Unlock()
	})

	db := openAuthKeyUpdateTestDB(t, "flush-lock.db")
	key := models.AuthKey{Name: "k1", Key: "k1", Status: new(true), AllowAll: new(true)}
	if err := db.Create(&key).Error; err != nil {
		t.Fatalf("create key: %v", err)
	}

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	if err := db.Callback().Update().Before("gorm:update").Register("block_flush_test", func(tx *gorm.DB) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}); err != nil {
		t.Fatalf("register callback: %v", err)
	}

	models.DB = db
	KeyUpdate(key.ID, time.Now())

	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		flushKeyUpdates(context.Background())
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("flushKeyUpdates did not enter DB update")
	}

	// 在 DB 写入阻塞期间，KeyUpdate 应能立即完成入队，不得等待 DB 锁
	enqueueDone := make(chan struct{})
	go func() {
		defer close(enqueueDone)
		KeyUpdate(key.ID, time.Now())
	}()

	select {
	case <-enqueueDone:
	case <-time.After(300 * time.Millisecond):
		close(release)
		<-flushDone
		t.Fatal("KeyUpdate blocked while flushKeyUpdates executed DB write")
	}

	close(release)
	<-flushDone

	// 阻塞期间新入队的计数应留在 pending map 中，供下一次 flush 写入
	mu.Lock()
	remaining := updateCounts[key.ID].Count
	mu.Unlock()
	if remaining != 1 {
		t.Fatalf("remaining queued count = %d, want 1", remaining)
	}
}

func TestKeyUpdateTracksDBReinitialization(t *testing.T) {
	oldDB := models.DB
	mu.Lock()
	oldKeyUpdateDB := keyUpdateDB
	oldCounts := updateCounts
	updateCounts = make(map[uint]KeyUpdateItem)
	keyUpdateDB = nil
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		models.DB = oldDB
		keyUpdateDB = oldKeyUpdateDB
		updateCounts = oldCounts
		mu.Unlock()
	})

	db1 := openAuthKeyUpdateTestDB(t, "db1.db")
	db2 := openAuthKeyUpdateTestDB(t, "db2.db")
	k1 := models.AuthKey{Name: "k1", Key: "k1", Status: new(true), AllowAll: new(true)}
	k2 := models.AuthKey{Name: "k2", Key: "k2", Status: new(true), AllowAll: new(true)}
	if err := db1.Create(&k1).Error; err != nil {
		t.Fatalf("create k1: %v", err)
	}
	if err := db2.Create(&k2).Error; err != nil {
		t.Fatalf("create k2: %v", err)
	}

	models.DB = db1
	KeyUpdate(k1.ID, time.Now())
	flushKeyUpdates(context.Background())

	models.DB = db2
	KeyUpdate(k2.ID, time.Now())
	flushKeyUpdates(context.Background())

	var got models.AuthKey
	if err := db2.First(&got, k2.ID).Error; err != nil {
		t.Fatalf("reload k2: %v", err)
	}
	if got.UsageCount != 1 {
		t.Fatalf("db2 k2.UsageCount = %d, want 1", got.UsageCount)
	}
}
