package datascope

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

//go:embed organization_expand.sql
var expandOrganization string

const organizationLock int64 = 0x4d41414453435031

var (
	ErrUninitializedDatabase = errors.New("当前 schema 未初始化账号和角色表")
	ErrDatabaseMismatch      = errors.New("连接的数据库与 --expect-db 不一致")
	ErrUnsafeBootstrap       = errors.New("现有组织归属不适合自动初始化")
	ErrMigrationBusy         = errors.New("另一个组织归属迁移正在运行")
)

type UserSummary struct {
	Total                    int64 `json:"total"`
	Unassigned               int64 `json:"unassigned"`
	Assigned                 int64 `json:"assigned"`
	InvalidOwnership         int64 `json:"invalidOwnership"`
	MissingPrimaryMembership int64 `json:"missingPrimaryMembership"`
	ConflictingPrimary       int64 `json:"conflictingPrimary"`
}

type OrganizationSummary struct {
	Tenants       int64 `json:"tenants"`
	Departments   int64 `json:"departments"`
	Memberships   int64 `json:"memberships"`
	DefaultTenant bool  `json:"defaultTenant"`
	DefaultRoot   bool  `json:"defaultRoot"`
}

type RoleSummary struct {
	Total        int64 `json:"total"`
	Unconfigured int64 `json:"unconfigured"`
}

// Report contains aggregate counts only; it never contains an account, role
// name, or business record. CanBootstrap is not an enforcement readiness flag.
type Report struct {
	SchemaName   string              `json:"schemaName"`
	Schema       string              `json:"schema"`
	Users        UserSummary         `json:"users"`
	Roles        RoleSummary         `json:"roles"`
	Organization OrganizationSummary `json:"organization"`
	CanBootstrap bool                `json:"canBootstrap"`
	Blockers     []string            `json:"blockers"`
	Schedule     *ScheduleReport     `json:"schedule,omitempty"`
	SmartDraft   *SmartDraftReport   `json:"smartDraft,omitempty"`
	Announcement *AnnouncementReport `json:"announcement,omitempty"`
}

type BootstrapResult struct {
	Report                    Report `json:"report"`
	UsersAssigned             int64  `json:"usersAssigned"`
	PrimaryMembershipsChanged int64  `json:"primaryMembershipsChanged"`
}

// Inspect reads a stable PostgreSQL snapshot without creating any schema or
// assigning any ownership, even when run using a write-capable database role.
func Inspect(ctx context.Context, db *sql.DB) (Report, error) {
	return inspectPlan(ctx, db, planOptions{})
}

type schedulePlanOptions struct {
	evidence     scheduleEvidence
	observeScope bool
}

type planOptions struct {
	schedule           *schedulePlanOptions
	smartDraft         bool
	smartDraftEvidence smartDraftEvidence
	announcement       bool
}

func inspectPlan(ctx context.Context, db *sql.DB, options planOptions) (Report, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback()
	database, schema, err := bindMigrationTarget(ctx, tx)
	if err != nil {
		return Report{}, err
	}
	shape := businessPlanShape{organizationComplete: true}
	if options.schedule != nil || options.smartDraft || options.announcement {
		if options.schedule != nil {
			if err := options.schedule.evidence.validateTarget(database, schema); err != nil {
				return Report{}, err
			}
		}
		// PostgreSQL raises an error instead of returning a misleading RLS-
		// filtered count when the operator's role is subject to a policy.
		if _, err := tx.ExecContext(ctx, `SET LOCAL row_security = off`); err != nil {
			return Report{}, err
		}
		if options.smartDraft {
			if err := options.smartDraftEvidence.validateTarget(database, schema); err != nil {
				return Report{}, err
			}
			shape, err = inspectSmartDraftShape(ctx, tx, schema)
		} else if options.announcement {
			shape, err = inspectAnnouncementShape(ctx, tx, schema)
		} else {
			shape, err = inspectScheduleShape(ctx, tx, schema)
		}
		if err != nil {
			return Report{}, err
		}
	}
	report, err := inspectOrganizationWithShape(ctx, tx, schema, shape.organizationComplete)
	if err != nil {
		return Report{}, err
	}
	organizationReady := report.Schema == "ready"
	if options.smartDraft {
		report.SmartDraft, err = inspectSmartDraft(ctx, tx, shape.state, organizationReady, options.smartDraftEvidence)
		if err != nil {
			return Report{}, err
		}
	}
	if schedule := options.schedule; schedule != nil {
		report.Schedule, err = inspectSchedule(ctx, tx, shape.state, organizationReady, schedule.evidence)
		if err != nil {
			return Report{}, err
		}
		if schedule.observeScope {
			report.Schedule.ScopeObservation, err = observeScheduleScope(ctx, tx, report.Schedule, organizationReady)
			if err != nil {
				return Report{}, err
			}
		}
	}
	if options.announcement {
		report.Announcement, err = inspectAnnouncement(ctx, tx, shape.state, organizationReady)
		if err != nil {
			return Report{}, err
		}
	}
	return report, tx.Commit()
}

// Bootstrap expands the legacy identity schema and assigns previously unmapped
// users to the default root, only for an unambiguous single-organization DB.
// Permission evaluation and business records are deliberately not changed.
func Bootstrap(ctx context.Context, db *sql.DB, expectedDatabase string) (BootstrapResult, error) {
	if strings.TrimSpace(expectedDatabase) == "" {
		return BootstrapResult{}, ErrDatabaseMismatch
	}
	// Include commits made before the identity/organization locks are acquired,
	// even when the connection defaults to a repeatable-read snapshot.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return BootstrapResult{}, err
	}
	defer tx.Rollback()
	database, schema, err := bindMigrationTarget(ctx, tx)
	if err != nil {
		return BootstrapResult{}, err
	}
	if database != expectedDatabase {
		return BootstrapResult{}, ErrDatabaseMismatch
	}
	if err := lockDataScopeMigration(ctx, tx); err != nil {
		return BootstrapResult{}, err
	}
	if err = requireLegacyIdentity(ctx, tx, schema); err != nil {
		return BootstrapResult{}, err
	}
	if _, err = tx.ExecContext(ctx, `LOCK TABLE sys_users, sys_authorities IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return BootstrapResult{}, err
	}
	before, err := inspectOrganization(ctx, tx, schema)
	if err != nil {
		return BootstrapResult{}, err
	}
	if before.Schema == "ready" {
		// Lock organization writers and recompute the plan before any assignments.
		if _, err = tx.ExecContext(ctx, `LOCK TABLE sys_tenants, sys_departments, sys_user_departments IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return BootstrapResult{}, err
		}
		before, err = inspectOrganization(ctx, tx, schema)
		if err != nil {
			return BootstrapResult{}, err
		}
	}
	if !before.CanBootstrap {
		return BootstrapResult{}, fmt.Errorf("%w: %s", ErrUnsafeBootstrap, strings.Join(before.Blockers, ", "))
	}
	if before.Schema == "unprepared" {
		if _, err = tx.ExecContext(ctx, expandOrganization); err != nil {
			return BootstrapResult{}, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO sys_tenants (code, name, is_default)
		VALUES ('default', '默认租户', true) ON CONFLICT (code) DO NOTHING`); err != nil {
		return BootstrapResult{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO sys_departments (tenant_id, code, name, path)
		SELECT id, 'root', '根部门', '/' FROM sys_tenants WHERE code = 'default'
		ON CONFLICT (tenant_id, code) DO NOTHING`); err != nil {
		return BootstrapResult{}, err
	}
	changedUsers, err := tx.ExecContext(ctx, `UPDATE sys_users AS u SET tenant_id = d.tenant_id, primary_department_id = d.id
		FROM sys_departments AS d JOIN sys_tenants AS t ON t.id = d.tenant_id
		WHERE t.code = 'default' AND d.code = 'root' AND u.deleted_at IS NULL
		  AND u.tenant_id IS NULL AND u.primary_department_id IS NULL`)
	if err != nil {
		return BootstrapResult{}, err
	}
	changedMemberships, err := tx.ExecContext(ctx, `INSERT INTO sys_user_departments (tenant_id, user_id, department_id, is_primary)
		SELECT u.tenant_id, u.id, u.primary_department_id, true FROM sys_users AS u
		WHERE u.deleted_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM sys_user_departments AS m WHERE m.user_id = u.id AND m.is_primary
		)
		ON CONFLICT (user_id, department_id) DO UPDATE SET is_primary = true`)
	if err != nil {
		return BootstrapResult{}, err
	}
	after, err := inspectOrganization(ctx, tx, schema)
	if err != nil {
		return BootstrapResult{}, err
	}
	if !after.CanBootstrap || after.Users.Unassigned != 0 || after.Users.MissingPrimaryMembership != 0 || !after.Organization.DefaultRoot {
		return BootstrapResult{}, ErrUnsafeBootstrap
	}
	usersAssigned, err := changedUsers.RowsAffected()
	if err != nil {
		return BootstrapResult{}, err
	}
	membershipsChanged, err := changedMemberships.RowsAffected()
	if err != nil {
		return BootstrapResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return BootstrapResult{}, err
	}
	return BootstrapResult{Report: after, UsersAssigned: usersAssigned, PrimaryMembershipsChanged: membershipsChanged}, nil
}

func lockDataScopeMigration(ctx context.Context, tx *sql.Tx) error {
	var locked bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, organizationLock).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return ErrMigrationBusy
	}
	return nil
}

func bindMigrationTarget(ctx context.Context, tx *sql.Tx) (string, string, error) {
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'; SET LOCAL statement_timeout = '30s'`); err != nil {
		return "", "", err
	}
	var database string
	var schema sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT current_database(), current_schema()`).Scan(&database, &schema); err != nil {
		return "", "", err
	}
	if !schema.Valid || schema.String == "information_schema" || strings.HasPrefix(schema.String, "pg_") {
		return "", "", ErrUninitializedDatabase
	}
	// Avoid accidentally joining tables spread across different search_path entries.
	_, err := tx.ExecContext(ctx, `SELECT pg_catalog.set_config('search_path', pg_catalog.quote_ident($1) || ', pg_temp', true)`, schema.String)
	return database, schema.String, err
}

func requireLegacyIdentity(ctx context.Context, tx *sql.Tx, schema string) error {
	var columns int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = $1 AND (
		(table_name = 'sys_users' AND column_name IN ('id', 'deleted_at')) OR
		(table_name = 'sys_authorities' AND column_name IN ('authority_id', 'deleted_at'))
	)`, schema).Scan(&columns)
	if err == nil && columns != 4 {
		return ErrUninitializedDatabase
	}
	return err
}

func inspectOrganization(ctx context.Context, tx *sql.Tx, schema string) (Report, error) {
	return inspectOrganizationWithShape(ctx, tx, schema, true)
}

func inspectOrganizationWithShape(ctx context.Context, tx *sql.Tx, schema string, organizationComplete bool) (Report, error) {
	report := Report{SchemaName: schema, Blockers: []string{}}
	if err := requireLegacyIdentity(ctx, tx, schema); err != nil {
		return report, err
	}
	var structures int
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_type = 'BASE TABLE'
			AND table_name IN ('sys_tenants', 'sys_departments', 'sys_user_departments')) +
		(SELECT count(*) FROM information_schema.columns WHERE table_schema = $1 AND (
			(table_name = 'sys_users' AND column_name IN ('tenant_id', 'primary_department_id')) OR
			(table_name = 'sys_authorities' AND column_name = 'data_scope')
		))`, schema).Scan(&structures); err != nil {
		return report, err
	}
	if structures != 6 || !organizationComplete {
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM sys_users WHERE deleted_at IS NULL),
			(SELECT count(*) FROM sys_authorities WHERE deleted_at IS NULL)`).Scan(&report.Users.Total, &report.Roles.Total); err != nil {
			return report, err
		}
		if structures == 0 {
			report.Schema, report.CanBootstrap = "unprepared", true
			report.Users.Unassigned, report.Roles.Unconfigured = report.Users.Total, report.Roles.Total
		} else {
			report.Schema, report.Blockers = "partial", []string{"partial_schema"}
		}
		return report, nil
	}
	report.Schema = "ready"
	if err := collectOrganization(ctx, tx, &report); err != nil {
		return report, err
	}
	switch {
	case report.Organization.Tenants > 1:
		report.Blockers = append(report.Blockers, "multiple_tenants")
	case report.Organization.Tenants == 1 && !report.Organization.DefaultTenant:
		report.Blockers = append(report.Blockers, "unexpected_default_tenant")
	}
	if report.Organization.Departments > 0 && !report.Organization.DefaultRoot {
		report.Blockers = append(report.Blockers, "unexpected_root_department")
	}
	if report.Users.InvalidOwnership > 0 || report.Users.ConflictingPrimary > 0 {
		report.Blockers = append(report.Blockers, "invalid_identity_ownership")
	}
	if (report.Users.Unassigned > 0 || report.Users.MissingPrimaryMembership > 0) &&
		(report.Organization.Departments > 1 || report.Roles.Unconfigured < report.Roles.Total) {
		report.Blockers = append(report.Blockers, "manual_assignment_required")
	}
	report.CanBootstrap = len(report.Blockers) == 0
	return report, nil
}

func collectOrganization(ctx context.Context, tx *sql.Tx, report *Report) error {
	org := &report.Organization
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM sys_tenants), (SELECT count(*) FROM sys_departments), (SELECT count(*) FROM sys_user_departments),
		EXISTS (SELECT 1 FROM sys_tenants WHERE is_default AND code = 'default' AND status = 'active'),
		EXISTS (SELECT 1 FROM sys_departments d JOIN sys_tenants t ON t.id = d.tenant_id
			WHERE t.is_default AND t.code = 'default' AND d.code = 'root' AND d.status = 'active' AND d.parent_id IS NULL AND d.path = '/')`).
		Scan(&org.Tenants, &org.Departments, &org.Memberships, &org.DefaultTenant, &org.DefaultRoot); err != nil {
		return err
	}
	users := &report.Users
	if err := tx.QueryRowContext(ctx, `SELECT count(*),
		count(*) FILTER (WHERE u.tenant_id IS NULL AND u.primary_department_id IS NULL),
		count(*) FILTER (WHERE d.id IS NOT NULL),
		count(*) FILTER (WHERE d.id IS NULL AND (u.tenant_id IS NOT NULL OR u.primary_department_id IS NOT NULL)),
		count(*) FILTER (WHERE d.id IS NOT NULL AND m.user_id IS NULL),
		count(*) FILTER (WHERE m.user_id IS NOT NULL AND (m.tenant_id IS DISTINCT FROM u.tenant_id OR m.department_id IS DISTINCT FROM u.primary_department_id))
		FROM sys_users AS u LEFT JOIN sys_departments AS d ON d.id = u.primary_department_id AND d.tenant_id = u.tenant_id
		LEFT JOIN sys_user_departments AS m ON m.user_id = u.id AND m.is_primary WHERE u.deleted_at IS NULL`).
		Scan(&users.Total, &users.Unassigned, &users.Assigned, &users.InvalidOwnership, &users.MissingPrimaryMembership, &users.ConflictingPrimary); err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE data_scope IS NULL) FROM sys_authorities WHERE deleted_at IS NULL`).
		Scan(&report.Roles.Total, &report.Roles.Unconfigured)
}
