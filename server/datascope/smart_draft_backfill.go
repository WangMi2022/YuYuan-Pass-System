package datascope

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const maxSmartDraftBackfillBatch = 500

var (
	ErrSmartDraftBackfillConfirmation     = errors.New("草稿回填必须同时指定 --expect-db、--expect-schema 和 --confirm-smart-draft-backfill")
	ErrSmartDraftBackfillBatch            = errors.New("草稿回填必须指定 1–500 的 --batch-size")
	ErrSmartDraftBackfillEvidenceRequired = errors.New("草稿回填必须提供 --smart-draft-evidence")
	ErrUnsafeSmartDraftBackfill           = errors.New("现有结构或数据状态不适合回填草稿归属")
)

type SmartDraftBackfillResult struct {
	SchemaName    string `json:"schemaName"`
	BatchSize     int    `json:"batchSize"`
	DraftsUpdated int64  `json:"draftsUpdated"`
}

// backfillSmartDraft fills one explicitly evidenced batch. Current membership or
// a previous plan never establishes historical ownership or authorizes a write.
func backfillSmartDraft(ctx context.Context, db *sql.DB, expectedDatabase, expectedSchema string, batchSize int, evidence smartDraftEvidence) (SmartDraftBackfillResult, error) {
	var result SmartDraftBackfillResult
	if batchSize < 1 || batchSize > maxSmartDraftBackfillBatch {
		return result, ErrSmartDraftBackfillBatch
	}
	if evidence.rowsJSON == "" {
		return result, ErrSmartDraftBackfillEvidenceRequired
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
	var origin bool
	if err := tx.QueryRowContext(ctx, `SELECT current_setting('session_replication_role') = 'origin'`).Scan(&origin); err != nil {
		return result, err
	}
	if !origin {
		return result, fmt.Errorf("%w: origin_session_required", ErrUnsafeSmartDraftBackfill)
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL row_security = off`); err != nil {
		return result, err
	}
	if err := lockDataScopeMigration(ctx, tx); err != nil {
		return result, err
	}
	if err := requireSmartDraftBackfillTarget(ctx, tx, schema); err != nil {
		return result, err
	}
	// LOCK without ONLY also fences declarative descendants. Resolve and verify
	// the six roots and each actual write relation again in the UPDATE statement.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE sys_tenants, sys_departments, sys_users, sys_user_departments, sys_authorities IN SHARE MODE;
		LOCK TABLE smart_drafts IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return result, err
	}
	if err := requireSmartDraftBackfillTarget(ctx, tx, schema); err != nil {
		return result, err
	}
	written, err := fillSmartDraftCandidates(ctx, tx, evidence, int64(batchSize))
	if err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return SmartDraftBackfillResult{SchemaName: schema, BatchSize: batchSize, DraftsUpdated: written}, nil
}

func requireSmartDraftBackfillTarget(ctx context.Context, tx *sql.Tx, schema string) error {
	state, err := checkSmartDraftExpansionTarget(ctx, tx, schema)
	if err != nil {
		if errors.Is(err, ErrUnsafeSmartDraftExpansion) {
			return fmt.Errorf("%w: smart_draft_structure_not_expanded", ErrUnsafeSmartDraftBackfill)
		}
		return err
	}
	if state != "expanded" {
		return fmt.Errorf("%w: smart_draft_tenant_schema_not_expanded", ErrUnsafeSmartDraftBackfill)
	}
	// Updating tenant_id can recompute generated columns, CHECKs and indexes.
	// Only simple immutable built-in scalar expressions have a proven write
	// contract; even pinned built-in function calls can have side effects.
	var generated, unsafeExpressions, unsafeIndexes bool
	if err := tx.QueryRowContext(ctx, `WITH RECURSIVE draft_relations(rel) AS (
		SELECT 'smart_drafts'::regclass::oid
		UNION
		SELECT i.inhrelid FROM draft_relations d
		JOIN pg_catalog.pg_inherits i ON i.inhparent = d.rel
	), indexes AS (
		SELECT i.*, c.relam FROM draft_relations d
		JOIN pg_catalog.pg_index i ON i.indrelid = d.rel
		JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
	), expression_trees AS (
		SELECT 'pg_catalog.pg_constraint'::regclass AS classid, c.oid, c.conrelid, c.conbin::text AS expression
		FROM draft_relations d JOIN pg_catalog.pg_constraint c ON c.conrelid = d.rel
		WHERE c.contype = 'c'
		UNION ALL
		SELECT 'pg_catalog.pg_class'::regclass, i.indexrelid, i.indrelid, node.expression
		FROM indexes i
		CROSS JOIN LATERAL (VALUES (i.indexprs::text), (i.indpred::text)) node(expression)
		WHERE node.expression IS NOT NULL
	)
	SELECT EXISTS (SELECT 1 FROM draft_relations d
		JOIN pg_catalog.pg_attribute a ON a.attrelid = d.rel
		WHERE a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated <> ''),
	EXISTS (SELECT 1 FROM expression_trees c WHERE c.expression IS NULL
		OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.expression, '[{]([A-Z][A-Z0-9_]*)[[:space:]]', 'g') token(parts)
			WHERE token.parts[1] NOT IN ('VAR', 'CONST', 'OPEXPR', 'BOOLEXPR', 'NULLTEST', 'BOOLEANTEST', 'RELABELTYPE'))
		OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.expression, ':(vartype|consttype|opresulttype|resulttype)[[:space:]]+([0-9]+)', 'g') token(parts)
			LEFT JOIN pg_catalog.pg_type t ON t.oid = token.parts[2]::oid
			WHERE t.oid IS NULL OR t.oid >= 16384::oid OR t.typnamespace <> 'pg_catalog'::regnamespace
				OR t.typtype <> 'b' OR t.typelem <> 0 OR t.typrelid <> 0)
		OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.expression, ':opno[[:space:]]+([0-9]+)', 'g') token(parts)
			LEFT JOIN pg_catalog.pg_operator o ON o.oid = token.parts[1]::oid
			LEFT JOIN pg_catalog.pg_proc p ON p.oid = o.oprcode
			WHERE o.oid IS NULL OR o.oid >= 16384::oid OR o.oprnamespace <> 'pg_catalog'::regnamespace
				OR p.oid IS NULL OR p.oid >= 16384::oid OR p.pronamespace <> 'pg_catalog'::regnamespace OR p.provolatile <> 'i')
		OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.expression, ':opfuncid[[:space:]]+([0-9]+)', 'g') token(parts)
			LEFT JOIN pg_catalog.pg_proc p ON p.oid = token.parts[1]::oid
			WHERE token.parts[1]::oid <> 0 AND (p.oid IS NULL OR p.oid >= 16384::oid
				OR p.pronamespace <> 'pg_catalog'::regnamespace OR p.provolatile <> 'i'))
		OR EXISTS (SELECT 1 FROM pg_catalog.pg_depend dep
			WHERE dep.classid = c.classid AND dep.objid = c.oid AND dep.deptype = 'n'
				AND NOT (dep.refclassid = 'pg_catalog.pg_class'::regclass AND dep.refobjid = c.conrelid AND dep.refobjsubid > 0))
	), EXISTS (SELECT 1 FROM indexes i
		LEFT JOIN pg_catalog.pg_am am ON am.oid = i.relam
		WHERE am.oid IS NULL OR am.oid >= 16384::oid OR am.amtype <> 'i'
			OR EXISTS (SELECT 1 FROM unnest(i.indclass) item(classid)
				LEFT JOIN pg_catalog.pg_opclass op ON op.oid = item.classid
				LEFT JOIN pg_catalog.pg_opfamily family ON family.oid = op.opcfamily
				WHERE op.oid IS NULL OR op.oid >= 16384::oid OR op.opcnamespace <> 'pg_catalog'::regnamespace
					OR op.opcmethod <> i.relam OR family.oid IS NULL OR family.oid >= 16384::oid
					OR family.opfnamespace <> 'pg_catalog'::regnamespace OR family.opfmethod <> i.relam)
	)`).Scan(&generated, &unsafeExpressions, &unsafeIndexes); err != nil {
		return err
	}
	if generated {
		return fmt.Errorf("%w: generated_draft_column", ErrUnsafeSmartDraftBackfill)
	}
	if unsafeExpressions {
		return fmt.Errorf("%w: unsafe_draft_write_expression", ErrUnsafeSmartDraftBackfill)
	}
	if unsafeIndexes {
		return fmt.Errorf("%w: unsafe_draft_index_method", ErrUnsafeSmartDraftBackfill)
	}
	org, err := inspectOrganization(ctx, tx, schema)
	if err != nil {
		return err
	}
	if org.Schema != "ready" {
		return fmt.Errorf("%w: organization_not_ready", ErrUnsafeSmartDraftBackfill)
	}
	return nil
}

func fillSmartDraftCandidates(ctx context.Context, tx *sql.Tx, evidence smartDraftEvidence, limit int64) (int64, error) {
	query := smartDraftRowsSQL(true, true) + `, held_locks AS MATERIALIZED (
		SELECT relation, mode FROM pg_catalog.pg_locks
		WHERE locktype = 'relation' AND pid = pg_catalog.pg_backend_pid() AND granted
	), write_fence AS MATERIALIZED (
		SELECT count(*) = 6 AS held FROM (VALUES
			('sys_tenants'::regclass, 'ShareLock'),
			('sys_departments'::regclass, 'ShareLock'),
			('sys_users'::regclass, 'ShareLock'),
			('sys_user_departments'::regclass, 'ShareLock'),
			('sys_authorities'::regclass, 'ShareLock'),
			('smart_drafts'::regclass, 'ShareRowExclusiveLock')
		) expected(rel, mode) JOIN held_locks l ON l.relation = expected.rel AND l.mode = expected.mode
	), candidates AS MATERIALIZED (
		SELECT record_id, expected_tenant_id FROM classified
		WHERE (SELECT held FROM write_fence) AND backfill = 'candidate'
		ORDER BY record_id LIMIT $3
	), written AS (
		UPDATE smart_drafts AS target SET tenant_id = c.expected_tenant_id FROM candidates c
		WHERE target.id = c.record_id AND target.tenant_id IS NULL AND target.tableoid IN (
			SELECT relation FROM held_locks WHERE mode = 'ShareRowExclusiveLock'
		)
		RETURNING target.id = c.record_id AND target.tenant_id IS NOT DISTINCT FROM c.expected_tenant_id AS matched
	)
	SELECT (SELECT held FROM write_fence), (SELECT count(*) FROM candidates), count(*), count(*) FILTER (WHERE matched IS NOT TRUE) FROM written`
	var fenceHeld bool
	var candidates, written, mismatches int64
	if err := tx.QueryRowContext(ctx, query, true, evidence.argument(), limit).Scan(&fenceHeld, &candidates, &written, &mismatches); err != nil {
		return 0, err
	}
	if !fenceHeld {
		return 0, fmt.Errorf("%w: smart_draft_lock_scope_changed", ErrUnsafeSmartDraftBackfill)
	}
	if written != candidates || written > limit || mismatches != 0 {
		return 0, fmt.Errorf("%w: unexpected_batch_result", ErrUnsafeSmartDraftBackfill)
	}
	return written, nil
}
