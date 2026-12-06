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
	tx, err := db.BeginTx(ctx, nil)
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

func checkScheduleExpansionTarget(ctx context.Context, tx *sql.Tx, schema string) (string, error) {
	shape, err := inspectScheduleShape(ctx, tx, schema)
	if err != nil {
		return "", err
	}
	if !shape.organizationComplete {
		return "", fmt.Errorf("%w: organization_structure_required", ErrUnsafeScheduleExpansion)
	}
	if shape.scheduleState != "available" {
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

func inspectScheduleTenantStructure(ctx context.Context, tx *sql.Tx) (state string, legacyKeysNotNull bool, err error) {
	err = tx.QueryRowContext(ctx, scheduleExpansionStateSQL).Scan(&state, &legacyKeysNotNull)
	return
}
