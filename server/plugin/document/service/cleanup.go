package service

import (
	"context"
	"sync"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/model"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	fileCleanupPollInterval = 5 * time.Second
	fileCleanupTimeout      = 10 * time.Second
	fileCleanupLease        = time.Minute
	fileCleanupInitialDelay = 30 * time.Second
	fileCleanupMaxDelay     = time.Hour
)

var fileCleanupWorkerOnce sync.Once

// StartFileCleanupWorker drains committed cleanup jobs on startup and periodically.
func StartFileCleanupWorker(ctx context.Context) {
	db := global.MAA_DB
	if db == nil {
		return
	}
	fileCleanupWorkerOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(fileCleanupPollInterval)
			defer ticker.Stop()
			for {
				for range 4 {
					cycleCtx, cancel := context.WithTimeout(ctx, fileCleanupLease/2)
					processed, err := processFileCleanup(cycleCtx, db, time.Now(), removeDocumentObject)
					cancel()
					if err != nil && ctx.Err() == nil && global.MAA_LOG != nil {
						global.MAA_LOG.Warn("处理文档原文件清理任务失败", zap.Error(err))
					}
					if !processed || err != nil {
						break
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	})
}

func newFileCleanupJob(doc model.Document) model.FileCleanupJob {
	return model.FileCleanupJob{
		DocumentID: doc.ID, FileKey: doc.FileKey, StorageType: doc.StorageType,
		StorageLocation: doc.StorageLocation, NextRunAt: time.Now().UTC(),
	}
}

func processFileCleanup(ctx context.Context, db *gorm.DB, now time.Time, remove func(context.Context, model.FileCleanupJob) error) (bool, error) {
	now = now.UTC()
	db = db.WithContext(ctx)
	var job model.FileCleanupJob
	var claimed bool
	if err := db.Transaction(func(tx *gorm.DB) error {
		query := tx.Where("next_run_at <= ?", now).Order("next_run_at, id").Limit(1)
		if tx.Dialector.Name() == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		if result := query.Find(&job); result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		result := tx.Model(&model.FileCleanupJob{}).
			Where("id = ? AND attempts = ? AND next_run_at <= ?", job.ID, job.Attempts, now).
			Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "next_run_at": now.Add(fileCleanupLease)})
		claimed = result.RowsAffected == 1
		return result.Error
	}); err != nil || !claimed {
		return false, err
	}
	job.Attempts++
	// Only the current lease owner may finish the job, even after a crash or retry.
	owned := db.Where("id = ? AND attempts = ?", job.ID, job.Attempts)
	attemptCtx, cancel := context.WithTimeout(ctx, fileCleanupTimeout)
	removeErr := remove(attemptCtx, job)
	cancel()
	if removeErr == nil {
		return true, owned.Delete(&model.FileCleanupJob{}).Error
	}

	delay := fileCleanupInitialDelay
	for n := uint(1); n < job.Attempts && delay < fileCleanupMaxDelay; n++ {
		delay *= 2
	}
	return true, owned.Model(&model.FileCleanupJob{}).Updates(map[string]any{
		"next_run_at": now.Add(min(delay, fileCleanupMaxDelay)),
		// Do not persist provider errors, which may include signed URLs or credentials.
		"last_error": "原文件清理失败，等待重试",
	}).Error
}
