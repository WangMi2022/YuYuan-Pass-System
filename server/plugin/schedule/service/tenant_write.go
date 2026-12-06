package service

import (
	"database/sql"
	"errors"
	"os"
	"strings"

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

// Match the active actor and primary membership requirements of the ownership
// plan. Lock all matching rows until the new schedule has been inserted.
const lockScheduleActorTenant = `
SELECT u.tenant_id
FROM sys_users u
JOIN sys_tenants t ON t.id = u.tenant_id
JOIN sys_departments d ON d.id = u.primary_department_id AND d.tenant_id = u.tenant_id
JOIN sys_user_departments m ON m.user_id = u.id AND m.tenant_id = u.tenant_id
    AND m.department_id = u.primary_department_id AND m.is_primary
WHERE u.id = $1 AND u.deleted_at IS NULL AND u.enable = 1
    AND u.tenant_id > 0 AND u.primary_department_id > 0
    AND t.status = 'active' AND d.status = 'active'
    AND (SELECT count(*) FROM sys_user_departments p WHERE p.user_id = u.id AND p.is_primary) = 1
FOR SHARE OF u, t, d, m`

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
func reuseScheduleRecord(db *gorm.DB, schedule *model.WorkSchedule, tenantID int64) (bool, error) {
	query := ownedScheduleQuery(db, schedule.UserID).Where("client_key = ?", schedule.ClientKey)
	if tenantID > 0 {
		query = query.Where("tenant_id = ?", tenantID)
	}
	var existing model.WorkSchedule
	err := query.First(&existing).Error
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
		if reuseExisting {
			if found, err := reuseScheduleRecord(db, schedule, 0); err != nil || found {
				return err
			}
		}
		return db.Create(schedule).Error
	}
	return withinScheduleTenantWrite(db, func(tx *gorm.DB) error {
		var tenantID int64
		err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, lockScheduleActorTenant, schedule.UserID).Scan(&tenantID)
		if errors.Is(err, sql.ErrNoRows) {
			return errScheduleOwnerUnverified
		}
		if err != nil {
			return err
		}
		if reuseExisting {
			if found, err := reuseScheduleRecord(tx, schedule, tenantID); err != nil || found {
				return err
			}
		}
		row := tenantScheduleInsert{WorkSchedule: *schedule, TenantID: tenantID}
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

func createDueScheduleReminder(db *gorm.DB, reminder *model.WorkScheduleNotification, tenantWrite bool) (bool, error) {
	dedupe := clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "schedule_id"}, {Name: "occurrence_at"}},
		DoNothing: true,
	}
	if !tenantWrite {
		result := db.Clauses(dedupe).Create(reminder)
		return result.RowsAffected > 0, result.Error
	}

	// The scan is not the authority: recheck the exact parent inside the same
	// transaction as the insert. A legacy NULL remains NULL even for a user
	// with a verified current organization.
	var tenantID sql.NullInt64
	err := db.Statement.ConnPool.QueryRowContext(db.Statement.Context, `
		SELECT tenant_id FROM work_schedules
		WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		FOR SHARE`, reminder.ScheduleID, reminder.UserID).Scan(&tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if tenantID.Valid && tenantID.Int64 <= 0 {
		return false, errors.New("父日程租户归属无效")
	}
	row := tenantReminderInsert{WorkScheduleNotification: *reminder, TenantID: tenantID}
	result := db.Table(reminder.TableName()).Clauses(dedupe).Create(&row)
	*reminder = row.WorkScheduleNotification
	return result.RowsAffected > 0, result.Error
}
