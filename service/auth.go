package service

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/atopos31/llmio/models"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var singleFlightGroup singleflight.Group

const (
	// authKeyLookupAttempts 是撞锁时的读重试次数。
	authKeyLookupAttempts = 3
	// authKeyInstantBusyWindow：一次失败快于它，说明 SQLite 根本没等——
	// 写者已进 PENDING 时 BUSY 不经过 busy_timeout，这种重试才有收益。
	// 等满了 busy_timeout 的是长锁，退避期间不会释放：直接交给 503，
	// 别把 3–5 秒的失败拖成 15 秒（还占着连接）。
	authKeyInstantBusyWindow = 500 * time.Millisecond
	// authKeyLookupBudget 是查询+退避的自身上限。singleflight 的函数体
	// 不跟随首个调用者的 ctx：它断开不该连累其他等待者（等待者仍按
	// 自己的 ctx 退出）。
	authKeyLookupBudget = 10 * time.Second
)

func GetAuthKey(ctx context.Context, key string) (*models.AuthKey, error) {
	ch := singleFlightGroup.DoChan(key, func() (any, error) {
		lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), authKeyLookupBudget)
		defer cancel()

		var lastErr error
		for attempt := range authKeyLookupAttempts {
			if attempt > 0 {
				sleepBackoff(lookupCtx, attempt)
			}
			start := time.Now()
			// 鉴权查询里绑定的是提交上来的令牌。GORM 默认日志会把参数渲染进 SQL，
			// 命中 ErrRecordNotFound 时正好把无效令牌写进日志；这里静默 GORM 日志，
			// 真正的库错误由调用方记录（不带令牌）。
			lookupDB := models.DB.Session(&gorm.Session{Logger: logger.Discard})
			authKey, err := gorm.G[models.AuthKey](lookupDB).Where("key = ?", key).Where("status = ?", true).First(lookupCtx)
			if err == nil {
				return &authKey, nil
			}
			if !IsBusyErr(err) {
				// 非撞锁错误（键不存在等）重试无意义。
				return &authKey, err
			}
			lastErr = err
			if time.Since(start) >= authKeyInstantBusyWindow {
				break
			}
		}
		return nil, lastErr
	})

	select {
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		authKey, ok := r.Val.(*models.AuthKey)
		if !ok || authKey == nil {
			return nil, fmt.Errorf("auth key lookup returned no value")
		}
		return authKey, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WarnIfAdminTokenRegisteredAsAuthKey 在启动时检查是否存在与管理令牌同值的 AuthKey。
//
// 同值时推理请求会按管理令牌处理（关闭管理令牌推理时直接拒绝），AuthKey 实际不可用，
// 因此记录 Warn 提示管理员为推理单独创建 AuthKey。日志中不包含任何令牌值。
// 检测使用短超时且静默 GORM 日志；失败只记录日志，不阻止启动。
func WarnIfAdminTokenRegisteredAsAuthKey(ctx context.Context, adminToken string) {
	if adminToken == "" || models.DB == nil {
		return
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var count int64
	err := models.DB.WithContext(lookupCtx).
		Session(&gorm.Session{Logger: logger.Discard}).
		Model(&models.AuthKey{}).
		Where("key = ?", adminToken).
		Count(&count).Error
	if err != nil {
		slog.Error("failed to check whether the admin TOKEN is registered as an AuthKey", "error", err)
		return
	}
	if count > 0 {
		slog.Warn("the admin TOKEN is also registered as an AuthKey; inference requests using it are treated as the admin TOKEN. Create a separate AuthKey for inference",
			"auth_keys_with_same_value", count)
	}
}

type KeyUpdateItem struct {
	Count  int
	UsedAt time.Time
}

var (
	updateCounts = make(map[uint]KeyUpdateItem)
	mu           sync.Mutex
	startOnce    sync.Once
	// keyUpdateDB 保存第一次入队时的 DB 句柄。后台协程不直接读 models.DB，
	// 避免与测试或重初始化时的全局变量赋值产生数据竞争。
	keyUpdateDB *gorm.DB
)

func KeyUpdate(keyID uint, usedAt time.Time) {
	mu.Lock()
	updateCounts[keyID] = KeyUpdateItem{
		Count:  updateCounts[keyID].Count + 1,
		UsedAt: usedAt,
	}
	if models.DB != nil {
		keyUpdateDB = models.DB
	}
	mu.Unlock()

	// 确保后台刷新协程只启动一次
	startOnce.Do(func() {
		go backgroundFlush()
	})
}

func flushKeyUpdates(ctx context.Context) {
	mu.Lock()
	db := keyUpdateDB
	if db == nil || len(updateCounts) == 0 {
		mu.Unlock()
		return
	}
	// 先交换出待写快照再释放互斥锁，避免数据库慢写入或撞锁期间阻塞鉴权路径同步入队。
	pending := updateCounts
	updateCounts = make(map[uint]KeyUpdateItem)
	mu.Unlock()

	for keyID, item := range pending {
		if err := db.Model(&models.AuthKey{}).WithContext(ctx).Where("id = ?", keyID).Updates(map[string]any{
			"usage_count":  gorm.Expr("usage_count + ?", item.Count),
			"last_used_at": item.UsedAt,
		}).Error; err != nil {
			slog.Error("Failed to update auth key usage count", "error", err)
		}
	}
}

func backgroundFlush() {
	for range time.Tick(10 * time.Second) {
		flushKeyUpdates(context.Background())
	}
}
