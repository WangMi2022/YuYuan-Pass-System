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

// Calendar edits cover update/delete only. Creation, import, reads and inbox
// rollout retain their independent contracts and switches.
const scheduleTenantCalendarEditEnv = "MAA_SCHEDULE_TENANT_CALENDAR_EDIT"

func scheduleTenantCalendarEditEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(scheduleTenantCalendarEditEnv)), "true")
}

// A nil replacement deletes the schedule. READ COMMITTED is deliberate: a
// worker can commit reminders while holding only a parent SHARE lock. After
// acquiring the parent UPDATE lock we must see those newly committed children,
// not a snapshot from before the lock wait. The parent lock prevents new scoped
// references through the validated foreign key and serializes all calendar edits.
func editTenantSchedule(db *gorm.DB, userID, id uint, replacement *model.WorkSchedule) (model.WorkSchedule, error) {
	empty := model.WorkSchedule{}
	if db.Dialector.Name() != "postgres" {
		return empty, errors.New("日程租户修改需要 PostgreSQL")
	}
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if tx.Error != nil {
		return empty, tx.Error
	}
	defer tx.Rollback()
	if err := datascope.PrepareScheduleTenantWrite(tx.Statement.Context, tx.Statement.ConnPool); err != nil {
		return empty, err
	}
	if err := requireTenantInboxStructure(tx); err != nil {
		return empty, err
	}
	scope, err := datascope.ResolvePersonalWrite(tx.Statement.Context, tx, userID)
	if errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
		return empty, errScheduleOwnerUnverified
	}
	if err != nil {
		return empty, err
	}
	parent, err := scope.Restrict(ownedScheduleQuery(tx, scope.UserID()))
	if err != nil {
		return empty, err
	}
	parent = parent.Where("work_schedules.id = ?", id).Session(&gorm.Session{})
	var current model.WorkSchedule
	if err := parent.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current).Error; err != nil {
		return empty, err
	}
	// Include read and soft-deleted reminders so their unique occurrence keys
	// can be reused. NULL, other-tenant and other-owner history remains outside
	// this authority; it is neither adopted nor deleted by a calendar edit.
	reminders, err := scope.Restrict(tx.Unscoped().Model(&model.WorkScheduleNotification{}))
	if err != nil {
		return empty, err
	}
	reminders = reminders.Where("work_schedule_notifications.schedule_id = ?", current.ID).Session(&gorm.Session{})
	if err := lockInboxRows(reminders.Select("work_schedule_notifications.id").Order("work_schedule_notifications.id ASC"), "UPDATE"); err != nil {
		return empty, err
	}
	var change *gorm.DB
	if replacement == nil {
		change = parent.Delete(&model.WorkSchedule{})
	} else {
		// The update projection never contains user, tenant, ID or client key.
		change = parent.Updates(scheduleUpdates(*replacement))
	}
	if change.Error != nil {
		return empty, change.Error
	}
	if change.RowsAffected != 1 {
		return empty, gorm.ErrRecordNotFound
	}
	if err := reminders.Delete(&model.WorkScheduleNotification{}).Error; err != nil {
		return empty, err
	}
	if replacement != nil {
		if err := parent.First(&current).Error; err != nil {
			return empty, err
		}
	}
	if err := tx.Commit().Error; err != nil {
		return empty, err
	}
	return current, nil
}
