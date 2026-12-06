package model

import "time"

// FileCleanupJob is an outbox item committed with the document's soft deletion.
// NextRunAt is also the lease deadline during an attempt; Attempts fences stale workers.
type FileCleanupJob struct {
	ID              uint                    `gorm:"primaryKey" json:"-"`
	DocumentID      uint                    `gorm:"index" json:"-"`
	CreatedAt       time.Time               `json:"-"`
	StorageType     string                  `gorm:"size:40;not null" json:"-"`
	StorageLocation DocumentStorageLocation `gorm:"embedded" json:"-"`
	FileKey         string                  `gorm:"size:500;not null" json:"-"`
	NextRunAt       time.Time               `gorm:"not null;index" json:"-"`
	Attempts        uint                    `gorm:"not null;default:0" json:"-"`
	LastError       string                  `gorm:"size:100" json:"-"`
}

func (FileCleanupJob) TableName() string { return "document_file_cleanup_jobs" }
