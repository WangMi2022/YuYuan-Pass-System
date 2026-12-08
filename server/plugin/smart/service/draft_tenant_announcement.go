package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	errAnnouncementDraftAccepted   = errors.New("该公告的日程草稿已确认，请直接查看日程")
	errAnnouncementDraftProcessing = errors.New("草稿正在处理或已经确认")
)

// announcementDraftSource is the projection a strict draft needs from the
// announcement, produced by the datascope seam and nothing else.
type announcementDraftSource = datascope.AnnouncementSource

// tenantAnnouncementDraft owns a fresh READ COMMITTED transaction and runs the
// whole create / reuse / refresh decision on one verified snapshot of the
// actor, the announcement source and the caller's own drafts. Announcement
// access goes through datascope.LoadAnnouncementSource, so department
// visibility is the actor's verified primary department and no role widens it.
func tenantAnnouncementDraft(ctx context.Context, db *gorm.DB, userID, announcementID uint) (model.SmartDraft, error) {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return model.SmartDraft{}, errors.New("草稿租户写入需要 PostgreSQL")
	}
	if db.Error != nil {
		return model.SmartDraft{}, db.Error
	}
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return model.SmartDraft{}, errors.New("草稿生成需要独立事务")
	}
	tx := db.WithContext(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: false})
	if tx.Error != nil {
		return model.SmartDraft{}, tx.Error
	}
	defer tx.Rollback()
	if err := tx.Exec("SET TRANSACTION READ WRITE").Error; err != nil {
		return model.SmartDraft{}, err
	}
	// Draft and schedule structure first (the target of a later accept), then
	// the announcement source structure, in one schema-bound transaction.
	if err := datascope.PrepareSmartDraftScheduleWrite(ctx, tx.Statement.ConnPool); err != nil {
		return model.SmartDraft{}, err
	}
	if err := datascope.PrepareAnnouncementSource(ctx, tx.Statement.ConnPool); err != nil {
		return model.SmartDraft{}, err
	}
	scope, err := datascope.ResolvePersonalWrite(ctx, tx, userID)
	if err != nil {
		return model.SmartDraft{}, err
	}
	// Lock the caller's newest own draft for this source so a concurrent
	// refresh of the same announcement serialises on one row.
	own, err := scope.Restrict(tx.Model(&model.SmartDraft{}))
	if err != nil {
		return model.SmartDraft{}, err
	}
	var existing model.SmartDraft
	lookupErr := own.Select(smartDraftModelColumns).
		Where("smart_drafts.draft_type = ? AND smart_drafts.source_id = ?", model.DraftTypeSchedule, announcementID).
		Order("smart_drafts.id DESC").Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing).Error
	hasExisting := lookupErr == nil
	if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return model.SmartDraft{}, lookupErr
	}
	now := time.Now()
	if hasExisting && existing.Status == model.DraftStatusAccepted {
		// An accepted draft is a completed fact: never refresh it in place.
		return model.SmartDraft{}, errAnnouncementDraftAccepted
	}
	if hasExisting && existing.Status == model.DraftStatusProcessing {
		return model.SmartDraft{}, errAnnouncementDraftProcessing
	}
	if hasExisting && existing.Status == model.DraftStatusDraft && (existing.ExpiresAt == nil || existing.ExpiresAt.After(now)) {
		// Reuse keeps the stored payload, but the source must still be a
		// readable, verified announcement of this tenant and department. A
		// source withdrawn or moved after the draft was created must not let
		// the draft be confirmed later. This is one primary-key read.
		if _, err := datascope.LoadAnnouncementSource(ctx, tx.Statement.ConnPool.(*sql.Tx), scope, announcementID); err != nil {
			return model.SmartDraft{}, err
		}
		if err := tx.Commit().Error; err != nil {
			return model.SmartDraft{}, err
		}
		return existing, nil
	}
	// Refresh (expired) or create: both need the verified source.
	source, err := datascope.LoadAnnouncementSource(ctx, tx.Statement.ConnPool.(*sql.Tx), scope, announcementID)
	if err != nil {
		return model.SmartDraft{}, err
	}
	payload := extractSchedule(source.Title, source.Content)
	expires := now.Add(24 * time.Hour)
	payload["announcementId"] = announcementID
	payload["clientKey"] = fmt.Sprintf("smart-announcement-%d", announcementID)
	confidence := payload["confidence"].(float64)
	dedupKey := fmt.Sprintf("schedule:%d:announcement:%d", userID, announcementID)
	if hasExisting {
		// Refresh keeps the same row and its verified ownership; the tenant
		// predicate is retained so a concurrently moved draft is not touched.
		refresh, err := scope.Restrict(tx.Model(&model.SmartDraft{}))
		if err != nil {
			return model.SmartDraft{}, err
		}
		update := refresh.Where("smart_drafts.id = ? AND smart_drafts.status = ?", existing.ID, model.DraftStatusDraft).
			Updates(map[string]any{"dedup_key": dedupKey, "status": model.DraftStatusDraft, "payload": payload, "confidence": confidence, "expires_at": expires, "last_error": ""})
		if update.Error != nil {
			return model.SmartDraft{}, update.Error
		}
		if update.RowsAffected != 1 {
			return model.SmartDraft{}, errors.New("草稿状态变更未完成")
		}
		existing.DedupKey, existing.Status, existing.Payload, existing.Confidence, existing.ExpiresAt, existing.LastError = &dedupKey, model.DraftStatusDraft, payload, confidence, &expires, ""
		if err := tx.Commit().Error; err != nil {
			return model.SmartDraft{}, err
		}
		return existing, nil
	}
	draft := model.SmartDraft{UserID: scope.UserID(), DedupKey: &dedupKey, DraftType: model.DraftTypeSchedule, SourceID: announcementID, Status: model.DraftStatusDraft, Payload: payload, Confidence: confidence, ExpiresAt: &expires}
	// The insert projection carries tenant_id without adding it to the model.
	// Restrict already bound the table, so the create must not name it again.
	row := struct {
		model.SmartDraft
		TenantID int64 `gorm:"column:tenant_id"`
	}{SmartDraft: draft, TenantID: scope.TenantID()}
	// Create derives its schema from the row itself (Table, not Model), the
	// same pattern the schedule dual write uses for its tenant insert. The
	// tenant value comes from the verified scope, so no predicate is needed.
	if err := tx.Table(draft.TableName()).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return model.SmartDraft{}, err
	}
	if row.ID == 0 {
		winner, err := scope.Restrict(tx.Model(&model.SmartDraft{}))
		if err != nil {
			return model.SmartDraft{}, err
		}
		if err := winner.Where("smart_drafts.dedup_key = ?", dedupKey).First(&draft).Error; err != nil {
			return model.SmartDraft{}, err
		}
	} else {
		draft = row.SmartDraft
	}
	if err := tx.Commit().Error; err != nil {
		return model.SmartDraft{}, err
	}
	return draft, nil
}

// isAnnouncementDraftBusinessError reports errors whose text is an intentional
// user-facing outcome and carries no schema, constraint or driver detail.
func isAnnouncementDraftBusinessError(err error) bool {
	return errors.Is(err, datascope.ErrAnnouncementSourceMissing) ||
		errors.Is(err, errAnnouncementDraftAccepted) ||
		errors.Is(err, errAnnouncementDraftProcessing) ||
		errors.Is(err, gorm.ErrRecordNotFound)
}
