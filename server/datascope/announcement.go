package datascope

import (
	"context"
	"database/sql"
	"fmt"
)

// AnnouncementReport describes current account and parent relationships only.
// Updates replace the publisher user_id with the editor; valid current accounts
// therefore establish neither the original creator nor historical ownership.
type AnnouncementReport struct {
	Schema        string                  `json:"schema"`
	Announcements *AnnouncementCounts     `json:"announcements,omitempty"`
	Reads         *AnnouncementReadCounts `json:"reads,omitempty"`
}

type AnnouncementCounts struct {
	Total                 int64            `json:"total"`
	SoftDeleted           int64            `json:"softDeleted"`
	CurrentPublisherValid int64            `json:"currentPublisherValid"`
	PublisherIssues       map[string]int64 `json:"publisherIssues"`
}

type AnnouncementReadCounts struct {
	Total              int64            `json:"total"`
	SoftDeleted        int64            `json:"softDeleted"`
	CurrentReaderValid int64            `json:"currentReaderValid"`
	ReaderIssues       map[string]int64 `json:"readerIssues"`
	ParentValid        int64            `json:"parentValid"`
	ParentIssues       map[string]int64 `json:"parentIssues"`
}

func inspectAnnouncementShape(ctx context.Context, tx scheduleCatalogQuerier, schema string) (businessPlanShape, error) {
	return inspectBusinessShape(ctx, tx, schema, `('business', 'gva_announcements_info', ARRAY['id', 'user_id', 'deleted_at'], true),
  ('business', 'gva_announcement_reads', ARRAY['id', 'user_id', 'announcement_id', 'deleted_at'], true)`)
}

func inspectAnnouncement(ctx context.Context, tx *sql.Tx, state string, organizationReady bool) (*AnnouncementReport, error) {
	report := &AnnouncementReport{Schema: state}
	if state != "available" {
		return report, nil
	}
	organization := unverifiedOrganization
	if organizationReady {
		organization = verifiedOrganization
	}
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`WITH account_organization AS (%s), accounts AS (
  SELECT u.id, CASE
   WHEN u.deleted_at IS NOT NULL THEN 'deleted_user'
   WHEN u.enable IS DISTINCT FROM 1 THEN 'inactive_user'
   ELSE COALESCE(o.issue, 'organization_unverified')
  END AS issue
  FROM sys_users u LEFT JOIN account_organization o ON o.id = u.id
 ), business_rows AS (
  SELECT false AS reading, a.deleted_at IS NOT NULL AS deleted, CASE
   WHEN COALESCE(a.user_id, 0) <= 0 THEN 'invalid_user_id'
   WHEN u.id IS NULL THEN 'missing_user'
   ELSE u.issue
  END AS account_issue, '' AS parent_issue
  FROM gva_announcements_info a LEFT JOIN accounts u ON u.id = a.user_id
  UNION ALL
  SELECT true, r.deleted_at IS NOT NULL, CASE
   WHEN COALESCE(r.user_id, 0) <= 0 THEN 'invalid_user_id'
   WHEN u.id IS NULL THEN 'missing_user'
   ELSE u.issue
  END, CASE
   WHEN COALESCE(r.announcement_id, 0) <= 0 THEN 'invalid_announcement_id'
   WHEN a.id IS NULL THEN 'missing_announcement'
   WHEN a.deleted_at IS NOT NULL THEN 'deleted_announcement'
   ELSE ''
  END
  FROM gva_announcement_reads r LEFT JOIN accounts u ON u.id = r.user_id
  LEFT JOIN gva_announcements_info a ON a.id = r.announcement_id
 ) SELECT reading, deleted, account_issue, parent_issue, count(*)
 FROM business_rows GROUP BY reading, deleted, account_issue, parent_issue`, organization))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	report.Announcements = &AnnouncementCounts{PublisherIssues: make(map[string]int64)}
	report.Reads = &AnnouncementReadCounts{ReaderIssues: make(map[string]int64), ParentIssues: make(map[string]int64)}
	for rows.Next() {
		var reading, deleted bool
		var accountIssue, parentIssue string
		var count int64
		if err := rows.Scan(&reading, &deleted, &accountIssue, &parentIssue, &count); err != nil {
			return nil, err
		}
		if reading {
			c := report.Reads
			c.Total += count
			if deleted {
				c.SoftDeleted += count
				continue
			}
			if accountIssue == "" {
				c.CurrentReaderValid += count
			} else {
				c.ReaderIssues[accountIssue] += count
			}
			if parentIssue == "" {
				c.ParentValid += count
			} else {
				c.ParentIssues[parentIssue] += count
			}
		} else {
			c := report.Announcements
			c.Total += count
			if deleted {
				c.SoftDeleted += count
				continue
			}
			if accountIssue == "" {
				c.CurrentPublisherValid += count
			} else {
				c.PublisherIssues[accountIssue] += count
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return report, nil
}
