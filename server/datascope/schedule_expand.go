package datascope

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

//go:embed schedule_expand.sql
var expandScheduleSQL string

//go:embed schedule_expand_state.sql
var scheduleExpansionStateSQL string

var ErrUnsafeScheduleExpansion = errors.New("现有结构不适合自动扩展日程归属")

type ScheduleExpansionResult struct {
	SchemaName   string `json:"schemaName"`
	TenantSchema string `json:"tenantSchema"`
	Applied      bool   `json:"applied"`
}

// ExpandSchedule prepares nullable ownership columns and exact-user foreign
// keys. It neither changes existing row values nor activates data scoping.
func ExpandSchedule(ctx context.Context, db *sql.DB, expectedDatabase string) (ScheduleExpansionResult, error) {
	if strings.TrimSpace(expectedDatabase) == "" {
		return ScheduleExpansionResult{}, ErrDatabaseMismatch
	}
	// Dependency-lock rechecks must observe commits made while waiting rather
	// than inherit the connection's default repeatable-read catalog snapshot.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return ScheduleExpansionResult{}, err
	}
	defer tx.Rollback()
	database, schema, err := bindMigrationTarget(ctx, tx)
	if err != nil {
		return ScheduleExpansionResult{}, err
	}
	if database != expectedDatabase {
		return ScheduleExpansionResult{}, ErrDatabaseMismatch
	}
	if err := lockDataScopeMigration(ctx, tx); err != nil {
		return ScheduleExpansionResult{}, err
	}
	if _, err := checkScheduleExpansionTarget(ctx, tx, schema); err != nil {
		return ScheduleExpansionResult{}, err
	}
	// Recheck after acquiring the target locks in dependency order. Even a
	// no-op must not combine catalog observations from before and after DDL.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE sys_users IN SHARE ROW EXCLUSIVE MODE;
		LOCK TABLE work_schedules, work_schedule_notifications IN ACCESS EXCLUSIVE MODE`); err != nil {
		return ScheduleExpansionResult{}, err
	}
	state, err := checkScheduleExpansionTarget(ctx, tx, schema)
	if err != nil {
		return ScheduleExpansionResult{}, err
	}
	if state == "expanded" {
		return ScheduleExpansionResult{SchemaName: schema, TenantSchema: state}, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, expandScheduleSQL); err != nil {
		return ScheduleExpansionResult{}, err
	}
	state, _, err = inspectScheduleTenantStructure(ctx, tx)
	if err != nil {
		return ScheduleExpansionResult{}, err
	}
	if state != "expanded" {
		return ScheduleExpansionResult{}, ErrUnsafeScheduleExpansion
	}
	if err := tx.Commit(); err != nil {
		return ScheduleExpansionResult{}, err
	}
	return ScheduleExpansionResult{SchemaName: schema, TenantSchema: state, Applied: true}, nil
}

type scheduleCatalogQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type scheduleWriteTx interface {
	scheduleCatalogQuerier
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// PrepareScheduleTenantWrite checks the expand-only contract in the caller's
// existing PostgreSQL transaction, without changing schema or reading records.
// Bind the current schema before taking write-compatible table locks, so the
// catalog contract, actor resolution and writes address the same relations.
func PrepareScheduleTenantWrite(ctx context.Context, tx scheduleWriteTx) error {
	var schema sql.NullString
	var replicationRole string
	if err := tx.QueryRowContext(ctx, `SELECT pg_catalog.current_schema(), pg_catalog.current_setting('session_replication_role')`).Scan(&schema, &replicationRole); err != nil {
		return err
	}
	if replicationRole != "origin" {
		return fmt.Errorf("%w: schedule_dual_write_requires_origin_session", ErrUnsafeScheduleExpansion)
	}
	if !schema.Valid || schema.String == "" || strings.HasPrefix(schema.String, "pg_") || schema.String == "information_schema" {
		return fmt.Errorf("%w: invalid_schedule_schema", ErrUnsafeScheduleExpansion)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.set_config('search_path', pg_catalog.quote_ident($1) || ', pg_temp', true)`, schema.String); err != nil {
		return err
	}
	// ROW EXCLUSIVE blocks trigger changes and backfill before a writer can
	// lock parent rows, but is compatible with ordinary concurrent inserts.
	for _, statement := range []string{
		`SET LOCAL lock_timeout = '3s'`,
		`SET LOCAL row_security = off`,
		`LOCK TABLE sys_tenants, sys_departments, sys_user_departments IN ACCESS SHARE MODE`,
		`LOCK TABLE sys_users, work_schedules, work_schedule_notifications IN ROW EXCLUSIVE MODE`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	state, err := checkScheduleExpansionTarget(ctx, tx, schema.String)
	if err != nil {
		return err
	}
	if state != "expanded" {
		return fmt.Errorf("%w: schedule_tenant_schema_not_expanded", ErrUnsafeScheduleExpansion)
	}
	return nil
}

// PrepareScheduleTenantRead validates the same complete expansion as writes,
// including reminder structure, but only takes ACCESS SHARE table locks after
// binding the current schema. It must run in the same read transaction as actor
// resolution and business queries;
// it neither migrates data nor claims the trigger protection of the write gate.
func PrepareScheduleTenantRead(ctx context.Context, tx scheduleWriteTx) error {
	var schema sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT pg_catalog.current_schema()`).Scan(&schema); err != nil {
		return err
	}
	if !schema.Valid || schema.String == "" || strings.HasPrefix(schema.String, "pg_") || schema.String == "information_schema" {
		return fmt.Errorf("%w: invalid_schedule_schema", ErrUnsafeScheduleExpansion)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.set_config('search_path', pg_catalog.quote_ident($1) || ', pg_temp', true)`, schema.String); err != nil {
		return err
	}
	for _, statement := range []string{
		`SET LOCAL lock_timeout = '3s'`,
		`SET LOCAL row_security = off`,
		`LOCK TABLE sys_tenants, sys_departments, sys_user_departments, sys_users,
			work_schedules, work_schedule_notifications IN ACCESS SHARE MODE`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	state, err := checkScheduleExpansionTarget(ctx, tx, schema.String)
	if err != nil {
		return err
	}
	if state != "expanded" {
		return fmt.Errorf("%w: schedule_tenant_schema_not_expanded", ErrUnsafeScheduleExpansion)
	}
	return nil
}

func checkScheduleExpansionTarget(ctx context.Context, tx scheduleCatalogQuerier, schema string) (string, error) {
	shape, err := inspectScheduleShape(ctx, tx, schema)
	if err != nil {
		return "", err
	}
	if !shape.organizationComplete {
		return "", fmt.Errorf("%w: organization_structure_required", ErrUnsafeScheduleExpansion)
	}
	if shape.state != "available" {
		return "", fmt.Errorf("%w: incomplete_schedule_schema", ErrUnsafeScheduleExpansion)
	}
	state, legacyKeysNotNull, err := inspectScheduleTenantStructure(ctx, tx)
	if err != nil {
		return "", err
	}
	// MATCH SIMPLE skips NULL tenant_id as intended, but a non-null tenant
	// must not be able to skip either owner/parent check using another NULL.
	if !legacyKeysNotNull {
		return "", fmt.Errorf("%w: nullable_legacy_keys", ErrUnsafeScheduleExpansion)
	}
	if state == "partial" {
		return "", fmt.Errorf("%w: partial_schedule_expansion", ErrUnsafeScheduleExpansion)
	}
	return state, nil
}

func inspectScheduleTenantStructure(ctx context.Context, tx scheduleCatalogQuerier) (state string, legacyKeysNotNull bool, err error) {
	err = tx.QueryRowContext(ctx, scheduleExpansionStateSQL).Scan(&state, &legacyKeysNotNull)
	return
}
