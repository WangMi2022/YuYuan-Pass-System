package datascope

import (
	"context"
	"database/sql"
	"fmt"
)

// SmartDraftReport verifies current owner relationships only. Neither an
// available schema nor a verified owner establishes historical tenant ownership.
type SmartDraftReport struct {
	Schema       string                    `json:"schema"`
	TenantSchema string                    `json:"tenantSchema,omitempty"`
	Drafts       *SmartDraftCounts         `json:"drafts,omitempty"`
	Backfill     *SmartDraftBackfillReport `json:"backfill,omitempty"`
}

// Backfill availability describes a read-only rehearsal, not authorization to
// write or proof that already assigned rows have historical evidence.
type SmartDraftBackfillReport struct {
	State    string                    `json:"state"`
	Blockers []string                  `json:"blockers"`
	Drafts   *SmartDraftBackfillCounts `json:"drafts,omitempty"`
}

type SmartDraftBackfillCounts struct {
	Candidates      int64            `json:"candidates"`
	AlreadyAssigned int64            `json:"alreadyAssigned"`
	Blocked         map[string]int64 `json:"blocked"`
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

func inspectSmartDraft(ctx context.Context, tx *sql.Tx, state string, organizationReady bool, evidence smartDraftEvidence) (*SmartDraftReport, error) {
	report := &SmartDraftReport{Schema: state}
	if state != "available" {
		return report, nil
	}
	tenantSchema, _, err := inspectSmartDraftTenantStructure(ctx, tx)
	if err != nil {
		return nil, err
	}
	report.TenantSchema = tenantSchema
	backfill := &SmartDraftBackfillReport{State: "blocked", Blockers: []string{}}
	if !organizationReady {
		backfill.Blockers = append(backfill.Blockers, "organization_not_ready")
	}
	if tenantSchema != "expanded" {
		backfill.Blockers = append(backfill.Blockers, "smart_draft_tenant_schema_not_expanded")
	}
	report.Backfill = backfill
	canRehearse := len(backfill.Blockers) == 0
	if canRehearse {
		backfill.State = "available"
		backfill.Drafts = &SmartDraftBackfillCounts{Blocked: make(map[string]int64)}
	}
	rows, err := tx.QueryContext(ctx, smartDraftRowsSQL(organizationReady, canRehearse)+`
		SELECT deleted, owner_issue, backfill, count(*) FROM classified GROUP BY deleted, owner_issue, backfill`, canRehearse, evidence.argument())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := &SmartDraftCounts{OwnerIssues: make(map[string]int64)}
	for rows.Next() {
		var deleted bool
		var issue, backfillStatus string
		var count int64
		if err := rows.Scan(&deleted, &issue, &backfillStatus, &count); err != nil {
			return nil, err
		}
		if !deleted && backfill.Drafts != nil {
			switch backfillStatus {
			case "candidate":
				backfill.Drafts.Candidates += count
			case "already_assigned":
				backfill.Drafts.AlreadyAssigned += count
			default:
				backfill.Drafts.Blocked[backfillStatus] += count
			}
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

// smartDraftRowsSQL is shared by the rehearsal and locked writer. All SQL
// fragments are fixed; historical evidence remains the only candidate source.
func smartDraftRowsSQL(organizationReady, withTenant bool) string {
	organization := unverifiedOrganization
	if organizationReady {
		organization = verifiedOrganization
	}
	tenant := "NULL::bigint"
	if withTenant {
		tenant = "d.tenant_id"
	}
	return fmt.Sprintf(`WITH historical_evidence AS (
		SELECT * FROM pg_catalog.jsonb_to_recordset($2::jsonb) AS e(draft_id bigint, user_id bigint, tenant_id bigint)
	), owner_organization AS (%s), owners AS (
		SELECT u.id, o.tenant_id AS expected_tenant_id, CASE
			WHEN u.deleted_at IS NOT NULL THEN 'deleted_user'
			WHEN u.enable IS DISTINCT FROM 1 THEN 'inactive_user'
			ELSE COALESCE(o.issue, 'organization_unverified')
		END AS issue
		FROM sys_users u LEFT JOIN owner_organization o ON o.id = u.id
	), business_rows AS (
		SELECT d.id, d.user_id AS owner_user_id, d.deleted_at IS NOT NULL AS deleted, %s AS tenant_id, o.expected_tenant_id, CASE
			WHEN COALESCE(d.user_id, 0) <= 0 THEN 'invalid_user_id'
			WHEN o.id IS NULL THEN 'missing_user'
			ELSE o.issue
		END AS owner_issue
		FROM smart_drafts d LEFT JOIN owners o ON o.id = d.user_id
	), classified AS (
		SELECT b.id AS record_id, b.expected_tenant_id, deleted, owner_issue, CASE
			WHEN NOT $1 OR deleted THEN ''
			WHEN owner_issue <> '' THEN owner_issue
			WHEN b.tenant_id IS NOT NULL AND b.tenant_id IS DISTINCT FROM b.expected_tenant_id THEN 'tenant_mismatch'
			WHEN b.tenant_id IS NOT NULL THEN 'already_assigned'
			WHEN e.draft_id IS NULL THEN 'historical_evidence_missing'
			WHEN e.user_id IS DISTINCT FROM b.owner_user_id OR e.tenant_id IS DISTINCT FROM b.expected_tenant_id THEN 'historical_evidence_mismatch'
			ELSE 'candidate'
		END AS backfill
		FROM business_rows b LEFT JOIN historical_evidence e ON e.draft_id = b.id
	)`, organization, tenant)
}
