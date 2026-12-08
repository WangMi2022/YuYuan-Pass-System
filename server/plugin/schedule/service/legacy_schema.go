package service

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	legacyScheduleTable = "work_schedules"
	legacyReminderTable = "work_schedule_notifications"
)

// legacyScheduleSchema qualifies both the ORM targets and SQL references used
// by the legacy paths. Appending pg_temp to search_path alone would still let
// a missing relation resolve to a temporary table.
type legacyScheduleSchema string

func (s legacyScheduleSchema) relation(table string) string {
	if s == "" {
		return table
	}
	return pgx.Identifier{string(s), table}.Sanitize()
}

func (s legacyScheduleSchema) table(db *gorm.DB, table string) *gorm.DB {
	if s == "" {
		return db
	}
	return db.Table("? AS "+table, clause.Table{Name: s.relation(table), Raw: true})
}

type legacyScheduleStorageError struct{ cause error }

func (e *legacyScheduleStorageError) Error() string { return "日程数据暂不可用" }
func (e *legacyScheduleStorageError) Unwrap() error { return e.cause }

// Resolve the schema on the same backend as the operation. On other dialects
// retain the transaction choices of the legacy callers.
func withLegacyScheduleSchema(db *gorm.DB, transactional bool, run func(*gorm.DB, legacyScheduleSchema) error) error {
	postgres := db.Dialector.Name() == "postgres"
	if !postgres && !transactional {
		return run(db, "")
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if !postgres {
			return run(tx, "")
		}
		var schema sql.NullString
		if err := tx.Raw(`SELECT pg_catalog.current_schema()`).Row().Scan(&schema); err != nil {
			return err
		}
		if !schema.Valid || schema.String == "" || strings.HasPrefix(schema.String, "pg_") || schema.String == "information_schema" {
			return errors.New("当前数据库日程 schema 无效")
		}
		return run(tx, legacyScheduleSchema(schema.String))
	})
	if postgres && err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return &legacyScheduleStorageError{cause: err}
	}
	return err
}
