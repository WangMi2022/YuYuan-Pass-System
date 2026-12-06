package initialize

import (
	"testing"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/model"
	"github.com/glebarez/sqlite"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// This is the document schema before storage locations were pinned.
type legacyDocument struct {
	global.MAA_MODEL
	Title        string `gorm:"size:180;not null;index"`
	OriginalName string `gorm:"size:255;not null"`
	FileExt      string `gorm:"size:30;index"`
	FileSize     int64
	MimeType     string `gorm:"size:120"`
	StorageType  string `gorm:"size:40"`
	FileKey      string `gorm:"size:500;not null"`
	FileURL      string `gorm:"size:800"`
	Content      string `gorm:"type:text"`
	Editable     bool   `gorm:"default:true"`
	Remarks      string `gorm:"type:text"`
}

func (legacyDocument) TableName() string { return "document_files" }

func TestGormPreservesLegacyDocumentsWithoutGuessingLocation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&legacyDocument{}); err != nil {
		t.Fatal(err)
	}
	legacy := legacyDocument{
		Title: "Legacy file", OriginalName: "legacy.md", FileExt: "md", StorageType: "minio",
		FileKey: "uploads/legacy.md", FileURL: "https://legacy.example.test/legacy.md", Content: "online content",
	}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	previousDB, previousLogger := global.MAA_DB, global.MAA_LOG
	global.MAA_DB, global.MAA_LOG = db, zap.NewNop()
	t.Cleanup(func() { global.MAA_DB, global.MAA_LOG = previousDB, previousLogger })
	for range 2 { // Idempotent on subsequent application startups.
		if err := Gorm(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	var got model.Document
	if err := db.First(&got, legacy.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.StorageType != legacy.StorageType || got.FileKey != legacy.FileKey || got.FileURL != legacy.FileURL ||
		got.Content != legacy.Content || got.StorageLocation != (model.DocumentStorageLocation{}) {
		t.Fatalf("existing document changed or was assigned a guessed location: %+v", got)
	}
	for _, column := range []string{"storage_root", "storage_endpoint", "storage_bucket", "storage_use_ssl"} {
		if !db.Migrator().HasColumn(&model.Document{}, column) {
			t.Fatalf("new document column missing after migration: %s", column)
		}
	}
	if !db.Migrator().HasTable(&model.FileCleanupJob{}) {
		t.Fatal("cleanup outbox was not migrated")
	}
}
