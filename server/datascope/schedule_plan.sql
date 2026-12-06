-- Shared row classification for the read-only plan and the locked write batch.
WITH historical_evidence AS (
    SELECT * FROM pg_catalog.jsonb_to_recordset($2::jsonb)
        AS e(schedule_id bigint, user_id bigint, tenant_id bigint)
), owner_organization AS (
    %[1]s
), owners AS (
    SELECT u.id, o.tenant_id AS expected_tenant_id, CASE
        WHEN u.deleted_at IS NOT NULL THEN 'deleted_user'
        WHEN u.enable IS DISTINCT FROM 1 THEN 'inactive_user'
        ELSE COALESCE(o.issue, 'organization_unverified')
    END AS issue
    FROM sys_users u LEFT JOIN owner_organization o ON o.id = u.id
), business_rows AS (
    SELECT %[4]s AS record_id, false AS notification, s.deleted_at IS NOT NULL AS deleted, CASE
        WHEN COALESCE(s.user_id, 0) <= 0 THEN 'invalid_user_id'
        WHEN o.id IS NULL THEN 'missing_user'
        ELSE o.issue
    END AS owner_issue, '' AS parent_issue,
    o.expected_tenant_id, %[2]s AS tenant_id, NULL::bigint AS parent_tenant_id,
    s.id AS evidence_schedule_id, s.user_id AS owner_user_id
    FROM work_schedules s LEFT JOIN owners o ON o.id = s.user_id
    UNION ALL
    SELECT %[5]s, true, n.deleted_at IS NOT NULL, CASE
        WHEN COALESCE(n.user_id, 0) <= 0 THEN 'invalid_user_id'
        WHEN o.id IS NULL THEN 'missing_user'
        ELSE o.issue
    END, CASE
        WHEN COALESCE(n.schedule_id, 0) <= 0 THEN 'invalid_schedule_id'
        WHEN s.id IS NULL THEN 'missing_schedule'
        WHEN s.deleted_at IS NOT NULL THEN 'deleted_schedule'
        WHEN s.user_id IS DISTINCT FROM n.user_id THEN 'owner_mismatch'
        ELSE ''
    END,
    o.expected_tenant_id, %[3]s, %[2]s, s.id, n.user_id
    FROM work_schedule_notifications n
    LEFT JOIN owners o ON o.id = n.user_id
    LEFT JOIN work_schedules s ON s.id = n.schedule_id
), classified AS (
    SELECT b.record_id, b.expected_tenant_id, b.notification, b.deleted, b.owner_issue, b.parent_issue, CASE
        WHEN NOT $1 OR b.deleted THEN ''
        WHEN b.owner_issue <> '' THEN b.owner_issue
        WHEN b.parent_issue <> '' THEN b.parent_issue
        WHEN b.tenant_id IS NOT NULL AND b.tenant_id IS DISTINCT FROM b.expected_tenant_id THEN 'tenant_mismatch'
        WHEN b.notification AND (b.tenant_id IS NOT NULL OR b.parent_tenant_id IS NOT NULL)
            AND b.parent_tenant_id IS DISTINCT FROM b.expected_tenant_id THEN 'parent_tenant_mismatch'
        WHEN b.tenant_id IS NOT NULL THEN 'already_assigned'
        WHEN e.schedule_id IS NULL THEN 'historical_evidence_missing'
        WHEN e.user_id IS DISTINCT FROM b.owner_user_id OR e.tenant_id IS DISTINCT FROM b.expected_tenant_id THEN 'historical_evidence_mismatch'
        WHEN b.notification AND b.parent_tenant_id IS NULL THEN 'waiting_for_parent'
        ELSE 'candidate'
    END AS backfill
    FROM business_rows b LEFT JOIN historical_evidence e ON e.schedule_id = b.evidence_schedule_id
)
