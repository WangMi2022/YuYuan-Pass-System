package datascope

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// PrepareSmartDraftTenantRead binds one schema and validates the complete
// expansion contract using only catalog reads and ACCESS SHARE relation locks.
// It does not apply the backfill writer's additional expression restrictions.
func PrepareSmartDraftTenantRead(ctx context.Context, tx scheduleWriteTx) error {
	var schema sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT pg_catalog.current_schema()`).Scan(&schema); err != nil {
		return err
	}
	if !schema.Valid || schema.String == "" || strings.HasPrefix(schema.String, "pg_") || schema.String == "information_schema" {
		return fmt.Errorf("%w: invalid_smart_draft_schema", ErrUnsafeSmartDraftExpansion)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.set_config('search_path', pg_catalog.quote_ident($1) || ', pg_temp', true)`, schema.String); err != nil {
		return err
	}
	for _, statement := range []string{
		`SET LOCAL lock_timeout = '3s'`,
		`SET LOCAL row_security = off`,
		`LOCK TABLE sys_tenants, sys_departments, sys_user_departments, sys_users, smart_drafts IN ACCESS SHARE MODE`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	state, err := checkSmartDraftExpansionTarget(ctx, tx, schema.String)
	if err != nil {
		return err
	}
	if state != "expanded" {
		return fmt.Errorf("%w: smart_draft_tenant_schema_not_expanded", ErrUnsafeSmartDraftExpansion)
	}
	return nil
}
