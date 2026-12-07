package datascope

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

//go:embed smart_draft_expand.sql
var expandSmartDraftSQL string

//go:embed smart_draft_expand_state.sql
var smartDraftExpansionStateSQL string

var ErrUnsafeSmartDraftExpansion = errors.New("现有结构不适合自动扩展草稿归属")

type SmartDraftExpansionResult struct {
	SchemaName   string `json:"schemaName"`
	TenantSchema string `json:"tenantSchema"`
	Applied      bool   `json:"applied"`
}

// ExpandSmartDraft adds nullable tenant ownership on an explicitly confirmed
// target. It does not assign historical ownership, change retry keys or enable
// application filtering. The entire expansion, including validation, is atomic.
func ExpandSmartDraft(ctx context.Context, db *sql.DB, expectedDatabase, expectedSchema string) (SmartDraftExpansionResult, error) {
	if strings.TrimSpace(expectedDatabase) == "" {
		return SmartDraftExpansionResult{}, ErrDatabaseMismatch
	}
	if strings.TrimSpace(expectedSchema) == "" {
		return SmartDraftExpansionResult{}, ErrSchemaMismatch
	}
	// Lock-wait rechecks need a new catalog snapshot even when the session's
	// default isolation is repeatable read.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return SmartDraftExpansionResult{}, err
	}
	defer tx.Rollback()
	database, schema, err := bindMigrationTarget(ctx, tx)
	if err != nil {
		return SmartDraftExpansionResult{}, err
	}
	if database != expectedDatabase {
		return SmartDraftExpansionResult{}, ErrDatabaseMismatch
	}
	if schema != expectedSchema {
		return SmartDraftExpansionResult{}, ErrSchemaMismatch
	}
	var replicationRole string
	if err := tx.QueryRowContext(ctx, `SELECT current_setting('session_replication_role')`).Scan(&replicationRole); err != nil {
		return SmartDraftExpansionResult{}, err
	}
	if replicationRole != "origin" {
		return SmartDraftExpansionResult{}, fmt.Errorf("%w: smart_draft_requires_origin_session", ErrUnsafeSmartDraftExpansion)
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL row_security = off`); err != nil {
		return SmartDraftExpansionResult{}, err
	}
	if err := lockDataScopeMigration(ctx, tx); err != nil {
		return SmartDraftExpansionResult{}, err
	}
	if _, err := checkSmartDraftExpansionTarget(ctx, tx, schema); err != nil {
		return SmartDraftExpansionResult{}, err
	}
	// Use dependency order and inspect again under locks, including for a no-op.
	// Organization metadata must remain stable while the owner FK is installed.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE sys_tenants, sys_departments, sys_user_departments IN ACCESS SHARE MODE;
		LOCK TABLE sys_users IN SHARE ROW EXCLUSIVE MODE;
		LOCK TABLE smart_drafts IN ACCESS EXCLUSIVE MODE`); err != nil {
		return SmartDraftExpansionResult{}, err
	}
	state, err := checkSmartDraftExpansionTarget(ctx, tx, schema)
	if err != nil {
		return SmartDraftExpansionResult{}, err
	}
	applied := state != "expanded"
	if applied {
		if _, err := tx.ExecContext(ctx, expandSmartDraftSQL); err != nil {
			return SmartDraftExpansionResult{}, err
		}
		state, err = checkSmartDraftExpansionTarget(ctx, tx, schema)
		if err != nil {
			return SmartDraftExpansionResult{}, err
		}
		if state != "expanded" {
			return SmartDraftExpansionResult{}, ErrUnsafeSmartDraftExpansion
		}
	}
	if err := tx.Commit(); err != nil {
		return SmartDraftExpansionResult{}, err
	}
	return SmartDraftExpansionResult{SchemaName: schema, TenantSchema: state, Applied: applied}, nil
}

func checkSmartDraftExpansionTarget(ctx context.Context, tx scheduleCatalogQuerier, schema string) (string, error) {
	shape, err := inspectSmartDraftShape(ctx, tx, schema)
	if err != nil {
		return "", err
	}
	if !shape.organizationComplete {
		return "", fmt.Errorf("%w: organization_structure_required", ErrUnsafeSmartDraftExpansion)
	}
	if shape.state != "available" {
		return "", fmt.Errorf("%w: incomplete_smart_draft_schema", ErrUnsafeSmartDraftExpansion)
	}
	state, legacySafe, err := inspectSmartDraftTenantStructure(ctx, tx)
	if err != nil {
		return "", err
	}
	if !legacySafe {
		return "", fmt.Errorf("%w: unsafe_smart_draft_legacy_keys_or_hooks", ErrUnsafeSmartDraftExpansion)
	}
	if state == "partial" {
		return "", fmt.Errorf("%w: partial_smart_draft_expansion", ErrUnsafeSmartDraftExpansion)
	}
	return state, nil
}

func inspectSmartDraftTenantStructure(ctx context.Context, tx scheduleCatalogQuerier) (state string, legacySafe bool, err error) {
	err = tx.QueryRowContext(ctx, smartDraftExpansionStateSQL).Scan(&state, &legacySafe)
	return
}
