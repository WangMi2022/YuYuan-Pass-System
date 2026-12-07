package datascope

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// PrepareSmartDraftScheduleWrite binds and gates every relation before the
// caller resolves the actor or locks a draft. It adds writer-only uniqueness
// requirements without tightening existing read or expansion contracts.
func PrepareSmartDraftScheduleWrite(ctx context.Context, tx scheduleWriteTx) error {
	var schema sql.NullString
	var role, isolation, mode string
	if err := tx.QueryRowContext(ctx, `SELECT pg_catalog.current_schema(), pg_catalog.current_setting('session_replication_role'), pg_catalog.current_setting('transaction_isolation'), pg_catalog.current_setting('transaction_read_only')`).Scan(&schema, &role, &isolation, &mode); err != nil {
		return err
	}
	if !schema.Valid || schema.String == "" || strings.HasPrefix(schema.String, "pg_") || schema.String == "information_schema" || role != "origin" || isolation != "read committed" || mode != "off" {
		return fmt.Errorf("%w: invalid_smart_draft_write_schema_or_session", ErrUnsafeSmartDraftExpansion)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.set_config('search_path', pg_catalog.quote_ident($1) || ', pg_temp', true)`, schema.String); err != nil {
		return err
	}
	for _, statement := range []string{
		`SET LOCAL lock_timeout = '3s'`,
		`SET LOCAL row_security = off`,
		`LOCK TABLE sys_tenants, sys_departments, sys_user_departments IN ACCESS SHARE MODE`,
		`LOCK TABLE sys_users, smart_drafts IN ROW EXCLUSIVE MODE`,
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
	if err := PrepareScheduleTenantWrite(ctx, tx); err != nil {
		return err
	}
	var valid bool
	if err := tx.QueryRowContext(ctx, smartDraftWriteUniqueIndexesSQL, schema.String).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("%w: smart_draft_write_unique_indexes_required", ErrUnsafeSmartDraftExpansion)
	}
	return nil
}

// Full, immediate schedule keys reserve deleted and unassigned rows too. The
// exact partial membership predicate excludes a concurrent second primary.
// Compare collation to each column (text/varchar do not have collation OID 0).
const smartDraftWriteUniqueIndexesSQL = `
SELECT bool_and(EXISTS (
 SELECT 1 FROM pg_catalog.pg_index i
 JOIN pg_catalog.pg_class t ON t.oid=i.indrelid
 JOIN pg_catalog.pg_namespace n ON n.oid=t.relnamespace
 JOIN pg_catalog.pg_class ix ON ix.oid=i.indexrelid
 JOIN pg_catalog.pg_am am ON am.oid=ix.relam AND am.amname='btree'
 WHERE n.nspname=$1 AND t.relname=required.relation
   AND i.indisunique AND i.indisvalid AND i.indisready AND i.indislive AND i.indimmediate
   AND i.indexprs IS NULL AND i.indnkeyatts=cardinality(required.keys) AND i.indnatts=i.indnkeyatts
   AND CASE WHEN required.predicate IS NULL THEN i.indpred IS NULL
       ELSE pg_catalog.pg_get_expr(i.indpred,i.indrelid)=required.predicate END
   AND ARRAY(SELECT a.attname::text FROM unnest(i.indkey) WITH ORDINALITY k(num,ord)
       JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.num AND NOT a.attisdropped
       ORDER BY k.ord)=required.keys
   AND NOT EXISTS (
       SELECT 1 FROM unnest(i.indkey) WITH ORDINALITY k(num,ord)
       JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.num
       LEFT JOIN pg_catalog.pg_opclass op ON op.oid=i.indclass[(k.ord-1)::integer]
       LEFT JOIN pg_catalog.pg_namespace onsp ON onsp.oid=op.opcnamespace
       WHERE i.indcollation[(k.ord-1)::integer]<>a.attcollation
          OR i.indoption[(k.ord-1)::integer]<>0
          OR onsp.nspname IS DISTINCT FROM 'pg_catalog' OR NOT op.opcdefault
          OR op.opcmethod<>am.oid
          OR op.opcname IS DISTINCT FROM CASE WHEN a.attname='user_id' THEN 'int8_ops' ELSE 'text_ops' END
   )
)) FROM (VALUES
 ('work_schedules',ARRAY['user_id','client_key']::text[],NULL::text),
 ('sys_user_departments',ARRAY['user_id']::text[],'is_primary'::text)
) required(relation,keys,predicate)`
