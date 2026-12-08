package service

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Inbox reads and read-state mutations roll out together, independently of
// calendar reads and tenant dual writes. This does not activate other endpoints.
const scheduleTenantInboxEnv = "MAA_SCHEDULE_TENANT_INBOX"

func scheduleTenantInboxEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(scheduleTenantInboxEnv)), "true")
}

func requireTenantInboxStructure(tx *gorm.DB) error {
	var valid bool
	err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, `SELECT EXISTS (
		SELECT 1 FROM pg_catalog.pg_constraint p
		JOIN pg_catalog.pg_attribute a ON a.attrelid=p.conrelid AND a.attnum=p.conkey[1]
		JOIN pg_catalog.pg_index i ON i.indexrelid=p.conindid
		WHERE p.conrelid='work_schedule_notifications'::regclass AND p.contype='p'
		  AND cardinality(p.conkey)=1 AND a.attname='id' AND a.attnotnull
		  AND a.atttypid='pg_catalog.int8'::regtype AND NOT a.attisdropped
		  AND i.indisunique AND i.indisvalid AND i.indisready AND i.indislive AND i.indimmediate
		  AND i.indpred IS NULL AND i.indexprs IS NULL AND i.indnkeyatts=1
	) AND EXISTS (
		SELECT 1 FROM pg_catalog.pg_attribute a
		WHERE a.attrelid='work_schedule_notifications'::regclass AND a.attname='read_at'
		  AND a.attnum>0 AND NOT a.attisdropped AND NOT a.attnotnull AND a.attgenerated=''
		  AND a.atttypid IN ('pg_catalog.timestamp'::regtype,'pg_catalog.timestamptz'::regtype)
	)`).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("提醒主键或已读状态结构未准备")
	}
	return nil
}

func tenantInboxQuery(tx *gorm.DB, scope datascope.PersonalScope) (*gorm.DB, error) {
	return scope.Restrict(ownedScheduleNotifications(tx, "", scope.UserID()).Where(`EXISTS (
		SELECT 1 FROM work_schedules tenant_parent
		WHERE tenant_parent.id = work_schedule_notifications.schedule_id
		  AND tenant_parent.user_id = work_schedule_notifications.user_id
		  AND tenant_parent.tenant_id = work_schedule_notifications.tenant_id
		  AND tenant_parent.deleted_at IS NULL)`))
}

func tenantScheduleNotifications(db *gorm.DB, userID uint, limit int) (scheduleResponse.NotificationResult, error) {
	empty := scheduleResponse.NotificationResult{List: make([]scheduleResponse.NotificationItem, 0)}
	if db.Dialector.Name() != "postgres" {
		return empty, errors.New("提醒租户范围需要 PostgreSQL")
	}
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if tx.Error != nil {
		return empty, tx.Error
	}
	defer tx.Rollback()
	if err := datascope.PrepareScheduleTenantRead(tx.Statement.Context, tx.Statement.ConnPool); err != nil {
		return empty, err
	}
	if err := requireTenantInboxStructure(tx); err != nil {
		return empty, err
	}
	scope, err := datascope.ResolvePersonalRead(tx.Statement.Context, tx, userID)
	if errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
		return empty, errScheduleOwnerUnverified
	}
	if err != nil {
		return empty, err
	}
	query, err := tenantInboxQuery(tx, scope)
	if err != nil {
		return empty, err
	}
	result, err := readScheduleNotifications(query, limit)
	if err != nil {
		return empty, err
	}
	if err := tx.Commit().Error; err != nil {
		return empty, err
	}
	return result, nil
}

// A fresh repeatable-read transaction fixes the eligible set. Lock parents in
// ID order before notifications, matching calendar update/delete's parent-first
// order. Parent or notification changes since the snapshot fail serialization;
// new arrivals are left unread for the next call. Even an already-read retry
// locks its exact parent and reminder before acknowledging success.
func markTenantInbox(db *gorm.DB, userID, id uint) error {
	if db.Dialector.Name() != "postgres" {
		return errors.New("提醒租户范围需要 PostgreSQL")
	}
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if tx.Error != nil {
		return tx.Error
	}
	defer tx.Rollback()
	if err := datascope.PrepareScheduleTenantWrite(tx.Statement.Context, tx.Statement.ConnPool); err != nil {
		return err
	}
	if err := requireTenantInboxStructure(tx); err != nil {
		return err
	}
	scope, err := datascope.ResolvePersonalWrite(tx.Statement.Context, tx, userID)
	if errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
		return errScheduleOwnerUnverified
	}
	if err != nil {
		return err
	}
	parents, err := scope.Restrict(ownedScheduleQuery(tx, scope.UserID()))
	if err != nil {
		return err
	}
	candidate := `EXISTS (SELECT 1 FROM work_schedule_notifications inbox_candidate
		WHERE inbox_candidate.schedule_id = work_schedules.id
		  AND inbox_candidate.user_id = work_schedules.user_id
		  AND inbox_candidate.tenant_id = work_schedules.tenant_id
		  AND inbox_candidate.deleted_at IS NULL`
	if id != 0 {
		parents = parents.Where(candidate+` AND inbox_candidate.id = ?)`, id)
	} else {
		parents = parents.Where(candidate + ` AND inbox_candidate.read_at IS NULL)`)
	}
	if err := lockInboxRows(parents.Select("work_schedules.id").Order("work_schedules.id ASC"), "SHARE"); err != nil {
		return err
	}
	target, err := tenantInboxQuery(tx, scope)
	if err != nil {
		return err
	}
	if id != 0 {
		target = target.Where("work_schedule_notifications.id = ?", id)
	} else {
		target = target.Where("work_schedule_notifications.read_at IS NULL")
	}
	target = target.Session(&gorm.Session{})
	if err := lockInboxRows(target.Select("work_schedule_notifications.id").Order("work_schedule_notifications.id ASC"), "UPDATE"); err != nil {
		return err
	}
	if id != 0 {
		err = markScheduleNotificationRead(target)
	} else {
		err = target.Update("read_at", time.Now()).Error
	}
	if err != nil {
		return err
	}
	return tx.Commit().Error
}

// Stream locked IDs rather than building an unbounded IN list for mark-all.
func lockInboxRows(query *gorm.DB, strength string) error {
	rows, err := query.Clauses(clause.Locking{Strength: strength}).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uint
		if err := rows.Scan(&id); err != nil {
			return err
		}
	}
	return rows.Err()
}
