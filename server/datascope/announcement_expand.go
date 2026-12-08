package datascope

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

//go:embed announcement_expand.sql
var expandAnnouncementSQL string

//go:embed announcement_expand_state.sql
var announcementExpansionStateSQL string

var ErrUnsafeAnnouncementExpansion = errors.New("现有结构不适合自动扩展公告归属")

type AnnouncementExpansionResult struct {
	SchemaName   string `json:"schemaName"`
	TenantSchema string `json:"tenantSchema"`
	Applied      bool   `json:"applied"`
}

// ExpandAnnouncement prepares nullable ownership on ordinary, unpartitioned
// tables. It does not infer history, change publisher semantics, or grant access.
func ExpandAnnouncement(ctx context.Context, db *sql.DB, expectedDatabase, expectedSchema string) (AnnouncementExpansionResult, error) {
	var result AnnouncementExpansionResult
	if strings.TrimSpace(expectedDatabase) == "" {
		return result, ErrDatabaseMismatch
	}
	if strings.TrimSpace(expectedSchema) == "" {
		return result, ErrSchemaMismatch
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	// pgx can inherit a previous/default read-only transaction setting.
	if _, err := tx.ExecContext(ctx, `SET TRANSACTION READ WRITE`); err != nil {
		return result, err
	}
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
	var origin bool
	if err := tx.QueryRowContext(ctx, `SELECT current_setting('session_replication_role') = 'origin'`).Scan(&origin); err != nil {
		return result, err
	}
	if !origin {
		return result, fmt.Errorf("%w: announcement_requires_origin_session", ErrUnsafeAnnouncementExpansion)
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL row_security = off`); err != nil {
		return result, err
	}
	if err := lockDataScopeMigration(ctx, tx); err != nil {
		return result, err
	}
	if _, err := checkAnnouncementExpansionTarget(ctx, tx, schema); err != nil {
		return result, err
	}
	// Freeze dependency metadata, including RI trigger modes, before business
	// DDL. No-op calls take the same locks and recheck the current RC snapshot.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE sys_tenants, sys_departments, sys_users, sys_user_departments, sys_authorities IN SHARE ROW EXCLUSIVE MODE;
LOCK TABLE gva_announcements_info, gva_announcement_reads IN ACCESS EXCLUSIVE MODE`); err != nil {
		return result, err
	}
	state, err := checkAnnouncementExpansionTarget(ctx, tx, schema)
	if err != nil {
		return result, err
	}
	applied := state != "expanded"
	if applied {
		if _, err := tx.ExecContext(ctx, expandAnnouncementSQL); err != nil {
			return result, err
		}
		state, err = checkAnnouncementExpansionTarget(ctx, tx, schema)
		if err != nil {
			return result, err
		}
		if state != "expanded" {
			return result, ErrUnsafeAnnouncementExpansion
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return AnnouncementExpansionResult{SchemaName: schema, TenantSchema: state, Applied: applied}, nil
}

func checkAnnouncementExpansionTarget(ctx context.Context, tx scheduleCatalogQuerier, schema string) (string, error) {
	shape, err := inspectAnnouncementShape(ctx, tx, schema)
	if err != nil {
		return "", err
	}
	if !shape.organizationComplete {
		return "", fmt.Errorf("%w: organization_structure_required", ErrUnsafeAnnouncementExpansion)
	}
	if shape.state != "available" {
		return "", fmt.Errorf("%w: incomplete_announcement_schema", ErrUnsafeAnnouncementExpansion)
	}
	var state string
	var safe bool
	if err := tx.QueryRowContext(ctx, announcementExpansionStateSQL).Scan(&state, &safe); err != nil {
		return "", err
	}
	if !safe {
		return "", fmt.Errorf("%w: unsafe_announcement_legacy_structure", ErrUnsafeAnnouncementExpansion)
	}
	if state == "partial" {
		return "", fmt.Errorf("%w: partial_announcement_expansion", ErrUnsafeAnnouncementExpansion)
	}
	return state, nil
}
