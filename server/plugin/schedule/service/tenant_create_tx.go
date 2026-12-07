package service

import (
	"context"
	"errors"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CreateOnceInTx composes with an outer business transaction. The caller must
// gate all business relations, ResolvePersonalWrite once, then lock its draft
// before calling here. This helper neither begins nor commits, and does not
// consult global connections or feature flags. Its result is tentative until
// the outer commit succeeds. A reused target stays SHARE locked until then.
func (s *workScheduleService) CreateOnceInTx(ctx context.Context, tx *gorm.DB, scope datascope.PersonalScope, payload scheduleRequest.WorkScheduleUpsert) (scheduleResponse.WorkSchedule, error) {
	zero := scheduleResponse.WorkSchedule{}
	if tx == nil {
		return zero, datascope.ErrInvalidPersonalScope
	}
	tx = tx.WithContext(ctx)
	query, err := scope.Restrict(ownedScheduleQuery(tx, scope.UserID()))
	if err != nil {
		return zero, err
	}
	schedule, err := scheduleFromPayload(scope.UserID(), payload)
	if err != nil {
		return zero, err
	}
	if schedule.ClientKey == "" {
		return zero, errors.New("请提供日程客户端标识")
	}
	var existing model.WorkSchedule
	err = query.Where("client_key = ?", schedule.ClientKey).Clauses(clause.Locking{Strength: "SHARE"}).First(&existing).Error
	if err == nil {
		return toScheduleResponse(existing), nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return zero, err
	}
	row := tenantScheduleInsert{WorkSchedule: schedule, TenantID: scope.TenantID()}
	insert := tx.Session(&gorm.Session{SkipDefaultTransaction: true}).Table(schedule.TableName()).Create(&row)
	if insert.Error != nil {
		return zero, insert.Error
	}
	if insert.RowsAffected != 1 || row.ID == 0 {
		return zero, errors.New("日程写入未完成")
	}
	// Re-read the persisted, scoped projection. A database hook that changes
	// ownership or suppresses an insert cannot yield a successful private result.
	query, err = scope.Restrict(ownedScheduleQuery(tx, scope.UserID()))
	if err != nil {
		return zero, err
	}
	if err := query.Where("id = ? AND client_key = ?", row.ID, schedule.ClientKey).Clauses(clause.Locking{Strength: "SHARE"}).First(&existing).Error; err != nil {
		return zero, err
	}
	return toScheduleResponse(existing), nil
}
