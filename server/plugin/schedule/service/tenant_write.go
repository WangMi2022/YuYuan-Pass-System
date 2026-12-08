package service

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const scheduleTenantDualWriteEnv = "MAA_SCHEDULE_TENANT_DUAL_WRITE"

var errScheduleOwnerUnverified = errors.New("当前账号的日程租户归属未验证")

func scheduleTenantDualWriteEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(scheduleTenantDualWriteEnv)), "true")
}

// The insert projection is intentionally not an application migration model.
// When disabled, neither the ORM models nor the legacy writes need tenant_id.
type tenantScheduleInsert struct {
	model.WorkSchedule
	TenantID int64 `gorm:"column:tenant_id"`
}

func withinScheduleTenantWrite(db *gorm.DB, write func(*gorm.DB) error) error {
	if db.Dialector.Name() != "postgres" {
		return errors.New("日程租户双写需要 PostgreSQL")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := datascope.PrepareScheduleTenantWrite(tx.Statement.Context, tx.Statement.ConnPool); err != nil {
			return err
		}
		return write(tx)
	})
}

// A retry reads before inserting; a real insert error is never treated as a
// successful retry. This avoids dialect-specific duplicate-error/upsert behavior.
func reuseScheduleRecord(query *gorm.DB, schedule *model.WorkSchedule) (bool, error) {
	var existing model.WorkSchedule
	err := query.Where("client_key = ?", schedule.ClientKey).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	*schedule = existing
	return true, nil
}

func createScheduleRecord(db *gorm.DB, schedule *model.WorkSchedule, reuseExisting bool) error {
	if !scheduleTenantDualWriteEnabled() {
		return withLegacyScheduleSchema(db, false, func(tx *gorm.DB, schema legacyScheduleSchema) error {
			schedules := schema.table(tx, legacyScheduleTable)
			if reuseExisting {
				if found, err := reuseScheduleRecord(ownedScheduleQuery(schedules, schedule.UserID), schedule); err != nil || found {
					return err
				}
			}
			return schedules.Create(schedule).Error
		})
	}
	return withinScheduleTenantWrite(db, func(tx *gorm.DB) error {
		scope, err := datascope.ResolvePersonalWrite(tx.Statement.Context, tx, schedule.UserID)
		if errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
			return errScheduleOwnerUnverified
		}
		if err != nil {
			return err
		}
		if reuseExisting {
			query, err := scope.Restrict(ownedScheduleQuery(tx, scope.UserID()))
			if err != nil {
				return err
			}
			if found, err := reuseScheduleRecord(query, schedule); err != nil || found {
				return err
			}
		}
		schedule.UserID = scope.UserID()
		row := tenantScheduleInsert{WorkSchedule: *schedule, TenantID: scope.TenantID()}
		if err := tx.Table(schedule.TableName()).Create(&row).Error; err != nil {
			return err
		}
		*schedule = row.WorkSchedule
		return nil
	})
}

type tenantReminderInsert struct {
	model.WorkScheduleNotification
	TenantID sql.NullInt64 `gorm:"column:tenant_id"`
}

// This read projection includes the additive column without making it part of
// the legacy ORM model or its migrations. QueryFields keeps its shape fixed.
type tenantReminderSource struct {
	model.WorkSchedule
	TenantID sql.NullInt64 `gorm:"column:tenant_id"`
}

func createDueScheduleReminder(db *gorm.DB, reminder *model.WorkScheduleNotification, tenantWrite bool, now time.Time) (bool, error) {
	dedupe := clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "schedule_id"}, {Name: "occurrence_at"}},
		DoNothing: true,
	}
	if !tenantWrite {
		result := db.Clauses(dedupe).Create(reminder)
		return result.RowsAffected > 0, result.Error
	}

	// The scan only identifies candidates. Lock and reload the exact active
	// parent before deriving content, occurrence and nullable tenant together.
	// Keep this SHARE lock until the same transaction commits the insertion.
	var source tenantReminderSource
	err := db.Session(&gorm.Session{QueryFields: true}).
		Where("work_schedules.id = ? AND work_schedules.user_id = ?", reminder.ScheduleID, reminder.UserID).
		Clauses(clause.Locking{Strength: "SHARE"}).First(&source).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if source.TenantID.Valid && source.TenantID.Int64 <= 0 {
		return false, errors.New("父日程租户归属无效")
	}
	day := startOfDay(now)
	occurrence, due := occurrenceAt(source.WorkSchedule, day)
	if !due || occurrence.Before(day) || occurrence.After(now) {
		return false, nil
	}
	*reminder = model.WorkScheduleNotification{
		UserID:       source.UserID,
		ScheduleID:   source.ID,
		OccurrenceAt: occurrence,
		Title:        source.Title,
		Content:      reminderContent(source.WorkSchedule),
	}
	// Historical NULL ownership remains unknown even for a currently verified
	// member; the global worker inherits only the locked parent's assignment.
	row := tenantReminderInsert{WorkScheduleNotification: *reminder, TenantID: source.TenantID}
	result := db.Table(reminder.TableName()).Clauses(dedupe).Create(&row)
	*reminder = row.WorkScheduleNotification
	return result.RowsAffected > 0, result.Error
}
