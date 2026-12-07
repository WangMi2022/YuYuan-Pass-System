package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	scheduleService "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/service"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const smartDraftTenantWriteEnv = "MAA_SMART_DRAFT_TENANT_WRITE"

var errSmartDraftDependencyUnverified = errors.New("草稿依赖的公告或资产业务租户归属尚未验证")

// The HTTP API uses Error() verbatim. Keep internal SQL, hook messages, object
// names and payload values behind this boundary; Unwrap is for trusted callers
// and tests only. Legacy flag-off errors are deliberately not changed.
type smartDraftWriteError struct{ cause error }

func (e *smartDraftWriteError) Error() string { return "草稿确认结果不可用，请核验状态" }
func (e *smartDraftWriteError) Unwrap() error { return e.cause }

func smartDraftTenantWriteEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(smartDraftTenantWriteEnv)), "true")
}

// acceptTenantScheduleDraft owns a fresh READ COMMITTED transaction so a row
// lock wait is followed by current status/payload/expiry checks. The private
// stored payload is the input; no historical source ownership is inferred.
func acceptTenantScheduleDraft(ctx context.Context, db *gorm.DB, userID, authorityID, draftID uint) (any, error) {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return nil, errors.New("草稿租户写入需要 PostgreSQL")
	}
	if db.Error != nil {
		return nil, db.Error
	}
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return nil, errors.New("草稿确认需要独立事务")
	}
	// Initialization can use the global connection. Warm it before Begin so a
	// one-connection pool cannot deadlock. Enforce again after the draft lock;
	// Casbin policy changes are not atomic with this database transaction.
	_ = permissionAllowed(authorityID, "/workSchedule/create", "POST")
	tx := db.WithContext(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: false})
	if tx.Error != nil {
		return nil, tx.Error
	}
	defer tx.Rollback()
	// database/sql maps ReadOnly=false to pgx's default mode, which can inherit
	// a read-only session default. Explicitly request READ WRITE before reads.
	if err := tx.Exec("SET TRANSACTION READ WRITE").Error; err != nil {
		return nil, err
	}
	if err := datascope.PrepareSmartDraftScheduleWrite(ctx, tx.Statement.ConnPool); err != nil {
		return nil, err
	}
	scope, err := datascope.ResolvePersonalWrite(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	query, err := scope.Restrict(tx.Model(&model.SmartDraft{}))
	if err != nil {
		return nil, err
	}
	var draft model.SmartDraft
	if err := query.Select(smartDraftModelColumns).Where("smart_drafts.id = ? AND smart_drafts.status = ?", draftID, model.DraftStatusDraft).Clauses(clause.Locking{Strength: "UPDATE"}).First(&draft).Error; err != nil {
		return nil, err
	}
	if draft.DraftType != model.DraftTypeSchedule {
		return nil, errSmartDraftDependencyUnverified
	}
	if draft.ExpiresAt != nil && !draft.ExpiresAt.After(time.Now()) {
		return nil, errors.New("草稿已过期，请重新生成")
	}
	if !permissionAllowed(authorityID, "/workSchedule/create", "POST") {
		return nil, errors.New("当前角色没有创建日程的权限")
	}
	transition := func(from, to string) error {
		query, err := scope.Restrict(tx.Model(&model.SmartDraft{}))
		if err != nil {
			return err
		}
		update := query.Where("smart_drafts.id = ? AND smart_drafts.status = ?", draft.ID, from).Updates(map[string]any{"status": to, "last_error": ""})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errors.New("草稿状态变更未完成")
		}
		return nil
	}
	if err := transition(model.DraftStatusDraft, model.DraftStatusProcessing); err != nil {
		return nil, err
	}
	clientKey, _ := draft.Payload["clientKey"].(string)
	title, _ := draft.Payload["title"].(string)
	date, _ := draft.Payload["date"].(string)
	scheduleTime, _ := draft.Payload["time"].(string)
	created, err := scheduleService.WorkSchedule.CreateOnceInTx(ctx, tx, scope, scheduleRequest.WorkScheduleUpsert{ClientKey: clientKey, Title: title, Date: date, Time: scheduleTime, Type: "announcement", Note: scheduleDraftNote(draft.Payload)})
	if err != nil {
		return nil, err
	}
	if err := transition(model.DraftStatusProcessing, model.DraftStatusAccepted); err != nil {
		return nil, err
	}
	if err := tx.Commit().Error; err != nil {
		return nil, err
	}
	return created, nil
}
