package datascope

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrAnnouncementSourceUnverified = errors.New("公告来源的租户及部门归属未验证")
	ErrAnnouncementSourceMissing    = errors.New("公告来源不存在或不可用于生成草稿")
)

// AnnouncementSource reads a published announcement as the tenant-scoped
// source of a schedule draft inside the caller's existing transaction.
//
// It is the single seam through which the smart-draft write path touches
// announcements: schema binding, structure verification, ownership
// projection and the read itself all live here, so callers never assemble
// an ownership predicate of their own. The returned row carries only the
// fields a draft needs plus the ownership that was verified.
type AnnouncementSource struct {
	ID           int64
	Title        string
	Content      string
	Status       string
	TenantID     int64
	DepartmentID int64
	CreatedBy    int64
}

// PrepareAnnouncementSource binds the current schema, takes read-compatible
// locks in the same order as the other tenant gates, and requires the full
// announcement expansion. It performs no data access and no DDL.
func PrepareAnnouncementSource(ctx context.Context, tx scheduleWriteTx) error {
	var schema sql.NullString
	var replicationRole string
	if err := tx.QueryRowContext(ctx, `SELECT pg_catalog.current_schema(), pg_catalog.current_setting('session_replication_role')`).Scan(&schema, &replicationRole); err != nil {
		return err
	}
	if replicationRole != "origin" {
		return fmt.Errorf("%w: announcement_source_requires_origin_session", ErrAnnouncementSourceUnverified)
	}
	if !schema.Valid || schema.String == "" || strings.HasPrefix(schema.String, "pg_") || schema.String == "information_schema" {
		return fmt.Errorf("%w: invalid_announcement_source_schema", ErrAnnouncementSourceUnverified)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.set_config('search_path', pg_catalog.quote_ident($1) || ', pg_temp', true)`, schema.String); err != nil {
		return err
	}
	for _, statement := range []string{
		`SET LOCAL lock_timeout = '3s'`,
		`SET LOCAL row_security = off`,
		`LOCK TABLE gva_announcements_info IN ACCESS SHARE MODE`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	state, err := checkAnnouncementExpansionTarget(ctx, tx, schema.String)
	if err != nil {
		if errors.Is(err, ErrUnsafeAnnouncementExpansion) {
			return fmt.Errorf("%w: announcement_tenant_schema_not_expanded", ErrAnnouncementSourceUnverified)
		}
		return err
	}
	if state != "expanded" {
		return fmt.Errorf("%w: announcement_tenant_schema_not_expanded", ErrAnnouncementSourceUnverified)
	}
	return nil
}

// LoadAnnouncementSource returns the published announcement identified by id
// only when its verified tenant and department equal the actor's. The scope
// must have been resolved on the same transaction; the caller's primary
// department is the single source of department visibility, so role grants
// (including 888/all) cannot widen it. NULL or mismatched ownership, other
// departments, non-published status and soft deletion all fail without a
// fallback to the legacy lookup.
func LoadAnnouncementSource(ctx context.Context, tx *sql.Tx, scope PersonalScope, announcementID uint) (AnnouncementSource, error) {
	if scope.tenantID <= 0 || scope.primaryDepartmentID <= 0 || scope.tx != tx || tx == nil || announcementID == 0 {
		return AnnouncementSource{}, ErrAnnouncementSourceUnverified
	}
	var source AnnouncementSource
	err := tx.QueryRowContext(ctx, `SELECT id, title, content, status, tenant_id, department_id, created_by
		FROM gva_announcements_info
		WHERE id = $1 AND deleted_at IS NULL
		  AND tenant_id = $2 AND department_id = $3 AND status = 'published'`,
		announcementID, scope.tenantID, scope.primaryDepartmentID).
		Scan(&source.ID, &source.Title, &source.Content, &source.Status, &source.TenantID, &source.DepartmentID, &source.CreatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return AnnouncementSource{}, ErrAnnouncementSourceMissing
	}
	if err != nil {
		return AnnouncementSource{}, err
	}
	return source, nil
}
