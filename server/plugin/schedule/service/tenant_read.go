package service

import (
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	"gorm.io/gorm"
)

// This switch covers calendar reads only, not inboxes or mutations. It is
// independent of dual writes and must remain off until rollout is approved.
const scheduleTenantCalendarReadEnv = "MAA_SCHEDULE_TENANT_CALENDAR_READ"

func loadCalendarSchedules(db *gorm.DB, userID uint, throughDate string) ([]model.WorkSchedule, error) {
	var schedules []model.WorkSchedule
	load := func(query *gorm.DB) error {
		if throughDate != "" {
			query = query.Where("schedule_date <= ?", throughDate)
		}
		return query.Order("schedule_date ASC, schedule_time ASC, id ASC").Find(&schedules).Error
	}
	if !strings.EqualFold(strings.TrimSpace(os.Getenv(scheduleTenantCalendarReadEnv)), "true") {
		if err := withLegacyScheduleSchema(db, false, func(tx *gorm.DB, schema legacyScheduleSchema) error {
			return load(ownedScheduleQuery(schema.table(tx, legacyScheduleTable), userID))
		}); err != nil {
			return nil, err
		}
		return schedules, nil
	}
	if db.Dialector.Name() != "postgres" {
		return nil, errors.New("日历租户读取需要 PostgreSQL")
	}
	// Begin, rather than GORM's nested Transaction/savepoint path, guarantees
	// this call owns a fresh snapshot and that these options are not ignored.
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if tx.Error != nil {
		return nil, tx.Error
	}
	defer tx.Rollback()
	if err := datascope.PrepareScheduleTenantRead(tx.Statement.Context, tx.Statement.ConnPool); err != nil {
		return nil, err
	}
	scope, err := datascope.ResolvePersonalRead(tx.Statement.Context, tx, userID)
	if errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
		return nil, errScheduleOwnerUnverified
	}
	if err != nil {
		return nil, err
	}
	query, err := scope.Restrict(ownedScheduleQuery(tx, scope.UserID()))
	if err != nil {
		return nil, err
	}
	if err := load(query); err != nil {
		return nil, err
	}
	if err := tx.Commit().Error; err != nil {
		return nil, err
	}
	return schedules, nil
}
