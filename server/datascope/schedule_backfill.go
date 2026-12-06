package datascope

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const maxScheduleBackfillBatch = 500

var (
	ErrScheduleBackfillBatch  = errors.New("日程回填必须指定 1–500 的 --batch-size")
	ErrSchemaMismatch         = errors.New("连接的 schema 与 --expect-schema 不一致")
	ErrUnsafeScheduleBackfill = errors.New("现有结构或数据状态不适合回填日程归属")
)

type ScheduleBackfillResult struct {
	SchemaName           string `json:"schemaName"`
	BatchSize            int    `json:"batchSize"`
	SchedulesUpdated     int64  `json:"schedulesUpdated"`
	NotificationsUpdated int64  `json:"notificationsUpdated"`
}

// backfillSchedule applies at most one batch, filling parents before reminders.
// All candidate checks and both updates use the same write fence, not an older plan.
func backfillSchedule(ctx context.Context, db *sql.DB, expectedDatabase, expectedSchema string, batchSize int, evidence scheduleEvidence) (ScheduleBackfillResult, error) {
	var result ScheduleBackfillResult
	if batchSize < 1 || batchSize > maxScheduleBackfillBatch {
		return result, ErrScheduleBackfillBatch
	}
	if evidence.rowsJSON == "" {
		return result, ErrScheduleEvidenceRequired
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	database, schema, err := bindMigrationTarget(ctx, tx)
	if err != nil {
		return result, err
	}
	if database != expectedDatabase {
		return result, ErrDatabaseMismatch
	}
	if schema != expectedSchema {
		return result, ErrSchemaMismatch
	}
	if err := evidence.validateTarget(database, schema); err != nil {
		return result, err
	}
	if err := lockDataScopeMigration(ctx, tx); err != nil {
		return result, err
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL row_security = off`); err != nil {
		return result, err
	}
	var origin bool
	if err := tx.QueryRowContext(ctx, `SELECT current_setting('session_replication_role') = 'origin'`).Scan(&origin); err != nil {
		return result, err
	}
	if !origin {
		return result, fmt.Errorf("%w: origin_session_required", ErrUnsafeScheduleBackfill)
	}
	if err := requireExpandedSchedule(ctx, tx, schema); err != nil {
		return result, err
	}
	// Freeze organization decisions and the two business tables until commit.
	// SHARE modes allow reads but preclude concurrent row changes or trigger DDL.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE sys_tenants, sys_departments, sys_users, sys_user_departments, sys_authorities IN SHARE MODE;
		LOCK TABLE work_schedules, work_schedule_notifications IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return result, err
	}
	if err := requireExpandedSchedule(ctx, tx, schema); err != nil {
		return result, err
	}
	org, err := inspectOrganization(ctx, tx, schema)
	if err != nil {
		return result, err
	}
	if org.Schema != "ready" {
		return result, fmt.Errorf("%w: organization_not_ready", ErrUnsafeScheduleBackfill)
	}
	if err := checkScheduleBackfillWrites(ctx, tx); err != nil {
		return result, err
	}

	rowsSQL := scheduleRowsSQL(true, true, true)
	schedules, err := fillScheduleCandidates(ctx, tx, rowsSQL, evidence, false, int64(batchSize))
	if err != nil {
		return result, err
	}
	var notifications int64
	if remaining := int64(batchSize) - schedules; remaining > 0 {
		notifications, err = fillScheduleCandidates(ctx, tx, rowsSQL, evidence, true, remaining)
		if err != nil {
			return result, err
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return ScheduleBackfillResult{SchemaName: schema, BatchSize: batchSize, SchedulesUpdated: schedules, NotificationsUpdated: notifications}, nil
}

func requireExpandedSchedule(ctx context.Context, tx *sql.Tx, schema string) error {
	state, err := checkScheduleExpansionTarget(ctx, tx, schema)
	if err != nil {
		return err
	}
	if state != "expanded" {
		return fmt.Errorf("%w: schedule_tenant_schema_not_expanded", ErrUnsafeScheduleBackfill)
	}
	return nil
}

func checkScheduleBackfillWrites(ctx context.Context, tx *sql.Tx) error {
	var stableKeys, noWriteHooks bool
	err := tx.QueryRowContext(ctx, `WITH RECURSIVE roots(rel) AS (
		VALUES ('work_schedules'::regclass::oid), ('work_schedule_notifications'::regclass::oid)
	), targets(rel) AS (
		SELECT rel FROM roots
		UNION ALL
		SELECT i.inhrelid FROM targets t JOIN pg_catalog.pg_inherits i ON i.inhparent = t.rel
	)
	SELECT (SELECT count(*) = 2 FROM roots r
		JOIN pg_catalog.pg_constraint p ON p.conrelid = r.rel
		JOIN pg_catalog.pg_attribute a ON a.attrelid = r.rel AND a.attnum = p.conkey[1]
		JOIN pg_catalog.pg_index i ON i.indexrelid = p.conindid
		WHERE p.contype = 'p' AND cardinality(p.conkey) = 1 AND a.attname = 'id' AND a.attnotnull
		AND a.atttypid IN ('pg_catalog.int2'::regtype, 'pg_catalog.int4'::regtype, 'pg_catalog.int8'::regtype)
		AND i.indisvalid AND i.indisunique AND i.indimmediate),
	NOT EXISTS (
		SELECT 1 FROM targets r JOIN pg_catalog.pg_trigger t ON t.tgrelid = r.rel
		WHERE NOT t.tgisinternal AND (t.tgtype & 16) <> 0 AND t.tgenabled IN ('O', 'A')
		UNION ALL
		SELECT 1 FROM targets r JOIN pg_catalog.pg_rewrite w ON w.ev_class = r.rel
		WHERE w.ev_type = '2' AND w.ev_enabled IN ('O', 'A')
	)`).Scan(&stableKeys, &noWriteHooks)
	if err != nil {
		return err
	}
	if !stableKeys {
		return fmt.Errorf("%w: stable_schedule_keys_required", ErrUnsafeScheduleBackfill)
	}
	if !noWriteHooks {
		// Extra hooks could write outside the selected batch or change other columns.
		return fmt.Errorf("%w: unsafe_schedule_write_hooks", ErrUnsafeScheduleBackfill)
	}
	return nil
}

func fillScheduleCandidates(ctx context.Context, tx *sql.Tx, rowsSQL string, evidence scheduleEvidence, notification bool, limit int64) (int64, error) {
	table := "work_schedules"
	if notification {
		table = "work_schedule_notifications"
	}
	// The table name is selected from the two literals above, never from input.
	// Name resolution can change if a schema is replaced; require the resolved
	// tables AND the actual update relation (including a partition) to be locked.
	query := rowsSQL + fmt.Sprintf(`, held_locks AS MATERIALIZED (
		SELECT relation, mode FROM pg_catalog.pg_locks
		WHERE locktype = 'relation' AND pid = pg_catalog.pg_backend_pid() AND granted
	), write_fence AS MATERIALIZED (
		SELECT count(*) = 7 AS held FROM (VALUES
			('sys_tenants'::regclass, 'ShareLock'),
			('sys_departments'::regclass, 'ShareLock'),
			('sys_users'::regclass, 'ShareLock'),
			('sys_user_departments'::regclass, 'ShareLock'),
			('sys_authorities'::regclass, 'ShareLock'),
			('work_schedules'::regclass, 'ShareRowExclusiveLock'),
			('work_schedule_notifications'::regclass, 'ShareRowExclusiveLock')
		) expected(rel, mode) JOIN held_locks l ON l.relation = expected.rel AND l.mode = expected.mode
	), candidates AS (
		SELECT record_id, expected_tenant_id FROM classified
		WHERE (SELECT held FROM write_fence) AND notification = $3 AND backfill = 'candidate'
		ORDER BY record_id LIMIT $4
	), written AS (
		UPDATE %s AS target SET tenant_id = c.expected_tenant_id FROM candidates c
		WHERE target.id = c.record_id AND target.tenant_id IS NULL AND target.tableoid IN (
			SELECT relation FROM held_locks WHERE mode = 'ShareRowExclusiveLock'
		)
		RETURNING target.id = c.record_id AND target.tenant_id IS NOT DISTINCT FROM c.expected_tenant_id AS matched
	)
	SELECT (SELECT held FROM write_fence), (SELECT count(*) FROM candidates), count(*), count(*) FILTER (WHERE NOT matched) FROM written`, table)
	var fenceHeld bool
	var candidates, written, mismatches int64
	if err := tx.QueryRowContext(ctx, query, true, evidence.argument(), notification, limit).Scan(&fenceHeld, &candidates, &written, &mismatches); err != nil {
		return 0, err
	}
	if !fenceHeld {
		return 0, fmt.Errorf("%w: schedule_lock_scope_changed", ErrUnsafeScheduleBackfill)
	}
	if written != candidates || written > limit || mismatches != 0 {
		return 0, fmt.Errorf("%w: unexpected_batch_result", ErrUnsafeScheduleBackfill)
	}
	return written, nil
}
