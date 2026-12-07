package datascope

import (
	"context"
	"fmt"
)

type businessPlanShape struct {
	state                string
	organizationComplete bool
}

// requiredBusiness contains fixed VALUES fragments supplied by this package.
// The schema is always bound as a query parameter. Count only shapes whose
// lookup keys enforce one row per id; ordinary inheritance can bypass that
// uniqueness, while declarative partitions preserve it.
func inspectBusinessShape(ctx context.Context, tx scheduleCatalogQuerier, schema, requiredBusiness string) (businessPlanShape, error) {
	var shape businessPlanShape
	var tables int
	var complete bool
	err := tx.QueryRowContext(ctx, fmt.Sprintf(`WITH required(section, table_name, columns, id_key) AS (VALUES
		%s,
		('owner', 'sys_users', ARRAY['id', 'enable', 'deleted_at'], true),
		('organization', 'sys_users', ARRAY['id', 'tenant_id', 'primary_department_id'], true),
		('organization', 'sys_tenants', ARRAY['id', 'code', 'status', 'is_default'], true),
		('organization', 'sys_departments', ARRAY['id', 'tenant_id', 'code', 'status', 'parent_id', 'path'], true),
		('organization', 'sys_user_departments', ARRAY['tenant_id', 'user_id', 'department_id', 'is_primary'], false)
	), relations AS (
		SELECT r.section, c.oid IS NOT NULL AS present,
			COALESCE(c.relkind IN ('r', 'p') AND (c.relkind = 'p' OR NOT EXISTS (
				SELECT 1 FROM pg_catalog.pg_inherits i WHERE i.inhparent = c.oid
			)) AND cardinality(r.columns) = (
				SELECT count(*) FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid
				AND a.attnum > 0 AND NOT a.attisdropped AND a.attname = ANY(r.columns)
			) AND (NOT r.id_key OR EXISTS (
				SELECT 1 FROM pg_catalog.pg_constraint p
				JOIN pg_catalog.pg_attribute a ON a.attrelid = p.conrelid AND a.attnum = p.conkey[1]
				WHERE p.conrelid = c.oid AND p.contype = 'p' AND cardinality(p.conkey) = 1 AND a.attname = 'id'
			)), false) AS complete
		FROM required r LEFT JOIN pg_catalog.pg_class c ON c.relname = r.table_name
		AND c.relnamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = $1)
	)
	SELECT count(*) FILTER (WHERE section = 'business' AND present),
		bool_and(complete) FILTER (WHERE section IN ('business', 'owner')),
		bool_and(complete) FILTER (WHERE section = 'organization')
	FROM relations`, requiredBusiness), schema).Scan(&tables, &complete, &shape.organizationComplete)
	if err != nil {
		return businessPlanShape{}, err
	}
	switch {
	case tables == 0:
		shape.state = "absent"
	case !complete:
		shape.state = "partial"
	default:
		shape.state = "available"
	}
	return shape, nil
}
