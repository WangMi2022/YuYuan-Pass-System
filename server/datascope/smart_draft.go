package datascope

import (
	"context"
	"database/sql"
	"fmt"
)

// SmartDraftReport verifies current owner relationships only. Neither an
// available schema nor a verified owner establishes historical tenant ownership.
type SmartDraftReport struct {
	Schema       string            `json:"schema"`
	TenantSchema string            `json:"tenantSchema,omitempty"`
	Drafts       *SmartDraftCounts `json:"drafts,omitempty"`
}

type SmartDraftCounts struct {
	Total       int64            `json:"total"`
	SoftDeleted int64            `json:"softDeleted"`
	Verified    int64            `json:"verified"`
	OwnerIssues map[string]int64 `json:"ownerIssues"`
}

func inspectSmartDraftShape(ctx context.Context, tx scheduleCatalogQuerier, schema string) (businessPlanShape, error) {
	return inspectBusinessShape(ctx, tx, schema, `('business', 'smart_drafts', ARRAY['id', 'user_id', 'deleted_at'], true)`)
}

func inspectSmartDraft(ctx context.Context, tx *sql.Tx, state string, organizationReady bool) (*SmartDraftReport, error) {
	report := &SmartDraftReport{Schema: state}
	if state != "available" {
		return report, nil
	}
	tenantSchema, _, err := inspectSmartDraftTenantStructure(ctx, tx)
	if err != nil {
		return nil, err
	}
	report.TenantSchema = tenantSchema
	organization := unverifiedOrganization
	if organizationReady {
		organization = verifiedOrganization
	}
	// Both fragments are fixed SQL. No payload, source, business target or
	// stored tenant value is read or interpreted as historical evidence.
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`WITH owner_organization AS (%s), owners AS (
		SELECT u.id, CASE
			WHEN u.deleted_at IS NOT NULL THEN 'deleted_user'
			WHEN u.enable IS DISTINCT FROM 1 THEN 'inactive_user'
			ELSE COALESCE(o.issue, 'organization_unverified')
		END AS issue
		FROM sys_users u LEFT JOIN owner_organization o ON o.id = u.id
	), classified AS (
		SELECT d.deleted_at IS NOT NULL AS deleted, CASE
			WHEN COALESCE(d.user_id, 0) <= 0 THEN 'invalid_user_id'
			WHEN o.id IS NULL THEN 'missing_user'
			ELSE o.issue
		END AS owner_issue
		FROM smart_drafts d LEFT JOIN owners o ON o.id = d.user_id
	)
	SELECT deleted, owner_issue, count(*) FROM classified GROUP BY deleted, owner_issue`, organization))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := &SmartDraftCounts{OwnerIssues: make(map[string]int64)}
	for rows.Next() {
		var deleted bool
		var issue string
		var count int64
		if err := rows.Scan(&deleted, &issue, &count); err != nil {
			return nil, err
		}
		counts.Total += count
		switch {
		case deleted:
			counts.SoftDeleted += count
		case issue != "":
			counts.OwnerIssues[issue] += count
		default:
			counts.Verified += count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	report.Drafts = counts
	return report, nil
}
