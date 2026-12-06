package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/config"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func documentTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return documentTestDBAt(t, ":memory:")
}

func openDocumentTestDB(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func documentTestDBAt(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db := openDocumentTestDB(t, dsn)
	previousDB, previousConfig := global.MAA_DB, global.MAA_CONFIG
	global.MAA_DB = db
	global.MAA_CONFIG = config.Server{System: config.System{OssType: "local"}, Local: config.Local{Path: "uploads", StorePath: t.TempDir()}}
	t.Cleanup(func() { global.MAA_DB, global.MAA_CONFIG = previousDB, previousConfig })
	if err := db.AutoMigrate(&model.Document{}, &model.FileCleanupJob{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func documentTestFile(t *testing.T, text string) *multipart.FileHeader {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "source.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, text); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	form, err := multipart.NewReader(&body, writer.Boundary()).ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = form.RemoveAll() })
	return form.File["file"][0]
}

func TestDeleteKeepsOriginalWhenDatabaseRejectsDeletion(t *testing.T) {
	db := documentTestDB(t)
	doc, err := Document.Upload(documentTestFile(t, "original contents"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TRIGGER reject_document_delete BEFORE UPDATE OF deleted_at ON document_files
		BEGIN SELECT RAISE(ABORT, 'document delete rejected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := Document.Delete(doc.ID); err == nil {
		t.Fatal("database rejected deletion but Delete returned success")
	}
	assertOriginalContents(t, doc.ID, "original contents")
	assertFileCleanupJobCount(t, db, 0)
}

func TestDeleteRollsBackWhenCleanupCannotBeEnqueued(t *testing.T) {
	db := documentTestDB(t)
	doc, err := Document.Upload(documentTestFile(t, "original contents"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TRIGGER reject_cleanup_job BEFORE INSERT ON document_file_cleanup_jobs
		BEGIN SELECT RAISE(ABORT, 'cleanup enqueue rejected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := Document.Delete(doc.ID); err == nil {
		t.Fatal("deletion committed without a durable cleanup job")
	}
	assertOriginalContents(t, doc.ID, "original contents")
	assertFileCleanupJobCount(t, db, 0)
}

func TestDocumentCleanupPersistsAcrossStorageOutageAndRestart(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "documents.sqlite")
	db := documentTestDBAt(t, dsn)
	doc, err := Document.Upload(documentTestFile(t, "original contents"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Document.Delete(doc.ID); err != nil {
		t.Fatal(err)
	}
	if err := Document.Delete(doc.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("duplicate Delete() = %v, want record not found", err)
	}
	assertFileCleanupJobCount(t, db, 1)
	startedAt := time.Now().UTC()
	const secretLikeProviderError = "fixture-provider-error-with-presigned-credential"
	processed, err := processFileCleanup(t.Context(), db, startedAt, func(ctx context.Context, job model.FileCleanupJob) error {
		if job.DocumentID != doc.ID || job.FileKey != doc.FileKey || job.StorageType != "local" || job.StorageLocation.StorageRoot != global.MAA_CONFIG.Local.StorePath {
			t.Fatalf("cleanup attempt picked a different original: %+v", job)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > fileCleanupTimeout {
			t.Fatalf("cleanup attempt has unbounded deadline: %v, %v", deadline, ok)
		}
		return errors.New(secretLikeProviderError)
	})
	if err != nil || !processed {
		t.Fatalf("first cleanup = %v, %v", processed, err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen the file database without running the original deletion or re-enqueuing it.
	db = openDocumentTestDB(t, dsn)
	var job model.FileCleanupJob
	if err := db.First(&job).Error; err != nil {
		t.Fatal(err)
	}
	if job.Attempts != 1 || !job.NextRunAt.Equal(startedAt.Add(fileCleanupInitialDelay)) ||
		job.LastError == "" || strings.Contains(job.LastError, secretLikeProviderError) {
		t.Fatalf("failed job was not retained with sanitized diagnostic and backoff: %+v", job)
	}
	if processed, err = processFileCleanup(t.Context(), db, startedAt, func(context.Context, model.FileCleanupJob) error {
		t.Fatal("retried before backoff expired")
		return nil
	}); err != nil || processed {
		t.Fatalf("early cleanup = %v, %v", processed, err)
	}
	if processed, err = processFileCleanup(t.Context(), db, job.NextRunAt.Add(time.Second), removeDocumentObject); err != nil || !processed {
		t.Fatalf("restarted cleanup = %v, %v", processed, err)
	}
	assertFileCleanupJobCount(t, db, 0)
}

func TestExpiredCleanupLeaseCanBeReclaimedWithoutStaleCompletion(t *testing.T) {
	db := documentTestDB(t)
	doc, err := Document.Upload(documentTestFile(t, "original contents"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Document.Delete(doc.ID); err != nil {
		t.Fatal(err)
	}
	firstAttempt := time.Now().UTC()
	nextAttempt := firstAttempt.Add(fileCleanupLease + time.Second)
	processed, err := processFileCleanup(t.Context(), db, firstAttempt, func(context.Context, model.FileCleanupJob) error {
		if early, err := processFileCleanup(t.Context(), db, firstAttempt.Add(time.Second), removeDocumentObject); err != nil || early {
			t.Fatalf("claimed unexpired lease: %v, %v", early, err)
		}
		if reclaimed, err := processFileCleanup(t.Context(), db, nextAttempt, func(context.Context, model.FileCleanupJob) error {
			return errors.New("still offline")
		}); err != nil || !reclaimed {
			t.Fatalf("did not reclaim expired lease: %v, %v", reclaimed, err)
		}
		return nil // A stale success must not drop a job scheduled by its new owner.
	})
	if err != nil || !processed {
		t.Fatalf("first cleanup = %v, %v", processed, err)
	}
	var job model.FileCleanupJob
	if err := db.First(&job).Error; err != nil {
		t.Fatal(err)
	}
	if job.Attempts != 2 || !job.NextRunAt.Equal(nextAttempt.Add(2*fileCleanupInitialDelay)) {
		t.Fatalf("stale worker changed the new lease outcome: %+v", job)
	}
}

func assertFileCleanupJobCount(t *testing.T, db *gorm.DB, want int64) {
	t.Helper()
	var got int64
	if err := db.Model(&model.FileCleanupJob{}).Count(&got).Error; err != nil || got != want {
		t.Fatalf("cleanup jobs = %d, %v; want %d", got, err, want)
	}
}
