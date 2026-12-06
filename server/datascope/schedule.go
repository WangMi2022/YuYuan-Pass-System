package datascope

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed schedule_plan.sql
var schedulePlanSQL string

// Keep the legacy and partial-schema path free of references to tables or
// columns that only exist after organization expansion.
const unverifiedOrganization = `SELECT NULL::bigint AS id, NULL::text AS issue WHERE false`

const verifiedOrganization = `SELECT u.id, CASE
	WHEN u.tenant_id IS NULL AND u.primary_department_id IS NULL AND m.total = 0 THEN 'unassigned_organization'
	WHEN COALESCE(u.tenant_id, 0) <= 0 OR COALESCE(u.primary_department_id, 0) <= 0
		OR t.id IS NULL OR d.id IS NULL OR m.total > 1 OR m.total <> m.matching THEN 'conflicting_organization'
	WHEN m.total = 0 THEN 'missing_primary_membership'
	WHEN t.status IS DISTINCT FROM 'active' OR d.status IS DISTINCT FROM 'active' THEN 'inactive_organization'
	ELSE ''
END AS issue
FROM sys_users u
LEFT JOIN sys_tenants t ON t.id = u.tenant_id
LEFT JOIN sys_departments d ON d.id = u.primary_department_id AND d.tenant_id = u.tenant_id
LEFT JOIN LATERAL (
	SELECT count(*) AS total, count(*) FILTER (WHERE tenant_id = u.tenant_id AND department_id = u.primary_department_id) AS matching
	FROM sys_user_departments WHERE user_id = u.id AND is_primary
) m ON true
WHERE u.deleted_at IS NULL AND u.enable = 1`

type ScheduleReport struct {
	Schema        string                      `json:"schema"`
	TenantSchema  string                      `json:"tenantSchema,omitempty"`
	Schedules     *ScheduleCounts             `json:"schedules,omitempty"`
	Notifications *ScheduleNotificationCounts `json:"notifications,omitempty"`
}

type ScheduleCounts struct {
	Total       int64            `json:"total"`
	SoftDeleted int64            `json:"softDeleted"`
	Verified    int64            `json:"verified"`
	OwnerIssues map[string]int64 `json:"ownerIssues"`
}

type ScheduleNotificationCounts struct {
	ScheduleCounts
	ParentIssues map[string]int64 `json:"parentIssues"`
}

type schedulePlanShape struct {
	scheduleState        string
	organizationComplete bool
}

func inspectScheduleShape(ctx context.Context, tx *sql.Tx, schema string) (schedulePlanShape, error) {
	// A present table with only the expected columns is not necessarily safe to
	// count. Every lookup key also needs an enforced single-column primary key.
	// Ordinary inheritance can bypass parent uniqueness and foreign keys;
	// declarative partitions preserve those constraints.
	var shape schedulePlanShape
	var tables int
	var complete bool
	err := tx.QueryRowContext(ctx, `WITH required(section, table_name, columns, id_key) AS (VALUES
		('schedule', 'work_schedules', ARRAY['id', 'user_id', 'deleted_at'], true),
		('schedule', 'work_schedule_notifications', ARRAY['schedule_id', 'user_id', 'deleted_at'], false),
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
	SELECT count(*) FILTER (WHERE section = 'schedule' AND present),
		bool_and(complete) FILTER (WHERE section IN ('schedule', 'owner')),
		bool_and(complete) FILTER (WHERE section = 'organization')
	FROM relations`, schema).Scan(&tables, &complete, &shape.organizationComplete)
	if err != nil {
		return schedulePlanShape{}, err
	}
	switch {
	case tables == 0:
		shape.scheduleState = "absent"
	case !complete:
		shape.scheduleState = "partial"
	default:
		shape.scheduleState = "available"
	}
	return shape, nil
}

func inspectSchedule(ctx context.Context, tx *sql.Tx, state string, organizationReady bool) (*ScheduleReport, error) {
	if state != "available" {
		return &ScheduleReport{Schema: state}, nil
	}

	tenantSchema, _, err := inspectScheduleTenantStructure(ctx, tx)
	if err != nil {
		return nil, err
	}
	report := &ScheduleReport{
		Schema:       "available",
		TenantSchema: tenantSchema,
		Schedules:    &ScheduleCounts{OwnerIssues: make(map[string]int64)},
		Notifications: &ScheduleNotificationCounts{
			ScheduleCounts: ScheduleCounts{OwnerIssues: make(map[string]int64)},
			ParentIssues:   make(map[string]int64),
		},
	}
	organizationSQL := unverifiedOrganization
	if organizationReady {
		organizationSQL = verifiedOrganization
	}
	// Both fragments are static; never interpolate schema or other input.
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(schedulePlanSQL, organizationSQL))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var notification, deleted bool
		var ownerIssue, parentIssue string
		var count int64
		if err := rows.Scan(&notification, &deleted, &ownerIssue, &parentIssue, &count); err != nil {
			return nil, err
		}
		counts := report.Schedules
		if notification {
			counts = &report.Notifications.ScheduleCounts
		}
		counts.Total += count
		if deleted {
			counts.SoftDeleted += count
			continue
		}
		if ownerIssue != "" {
			counts.OwnerIssues[ownerIssue] += count
		}
		if parentIssue != "" {
			report.Notifications.ParentIssues[parentIssue] += count
		}
		if ownerIssue == "" && parentIssue == "" {
			counts.Verified += count
		}
	}
	return report, rows.Err()
}
