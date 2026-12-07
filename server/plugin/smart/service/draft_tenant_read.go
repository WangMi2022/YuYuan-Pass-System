package service

import (
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	commonRequest "github.com/WangMi2022/mit-assets-admin/server/model/common/request"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"gorm.io/gorm"
)

const smartDraftTenantReadEnv = "MAA_SMART_DRAFT_TENANT_READ"

func smartDraftTenantReadEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(smartDraftTenantReadEnv)), "true")
}

// The pilot owns a fresh snapshot for actor resolution, count and projection.
// No result escapes a failed query or commit, and nested transactions cannot
// silently ignore the requested isolation and read-only options.
func readTenantDrafts(db *gorm.DB, userID uint, draftType string, pageInfo *commonRequest.PageInfo, paged bool) ([]model.SmartDraft, int64, error) {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return nil, 0, errors.New("草稿租户读取需要 PostgreSQL")
	}
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer tx.Rollback()
	if err := datascope.PrepareSmartDraftTenantRead(tx.Statement.Context, tx.Statement.ConnPool); err != nil {
		return nil, 0, err
	}
	scope, err := datascope.ResolvePersonalRead(tx.Statement.Context, tx, userID)
	if err != nil {
		return nil, 0, err
	}
	query, err := scope.Restrict(tx.Model(&model.SmartDraft{}).Where("user_id = ?", scope.UserID()))
	if err != nil {
		return nil, 0, err
	}
	if draftType != "" {
		query = query.Where("draft_type = ?", draftType)
	}
	var total int64
	if paged {
		if err := query.Count(&total).Error; err != nil {
			return nil, 0, err
		}
	}
	var rows []model.SmartDraft
	query = query.Select(smartDraftModelColumns)
	if paged {
		if pageInfo == nil {
			return nil, 0, errors.New("草稿分页参数不能为空")
		}
		query = query.Order("created_at DESC, id DESC").Scopes(pageInfo.Paginate())
	} else {
		query = query.Order("created_at DESC").Limit(100)
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	if err := tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}
