-- Return aggregated buckets, never business records or their identifiers.
WITH owner_organization AS (
    %[1]s
), owners AS (
    SELECT u.id, o.tenant_id AS expected_tenant_id, CASE
        WHEN u.deleted_at IS NOT NULL THEN 'deleted_user'
        WHEN u.enable IS DISTINCT FROM 1 THEN 'inactive_user'
        ELSE COALESCE(o.issue, 'organization_unverified')
    END AS issue
    FROM sys_users u LEFT JOIN owner_organization o ON o.id = u.id
), business_rows AS (
    SELECT false AS notification, s.deleted_at IS NOT NULL AS deleted, CASE
        WHEN COALESCE(s.user_id, 0) <= 0 THEN 'invalid_user_id'
        WHEN o.id IS NULL THEN 'missing_user'
        ELSE o.issue
    END AS owner_issue, '' AS parent_issue,
    o.expected_tenant_id, %[2]s AS tenant_id, NULL::bigint AS parent_tenant_id
    FROM work_schedules s LEFT JOIN owners o ON o.id = s.user_id
    UNION ALL
    SELECT true, n.deleted_at IS NOT NULL, CASE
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
    o.expected_tenant_id, %[3]s, %[2]s
    FROM work_schedule_notifications n
    LEFT JOIN owners o ON o.id = n.user_id
    LEFT JOIN work_schedules s ON s.id = n.schedule_id
), classified AS (
    SELECT notification, deleted, owner_issue, parent_issue, CASE
        WHEN NOT $1 OR deleted THEN ''
        WHEN owner_issue <> '' THEN owner_issue
        WHEN parent_issue <> '' THEN parent_issue
        WHEN tenant_id IS NOT NULL AND tenant_id IS DISTINCT FROM expected_tenant_id THEN 'tenant_mismatch'
        WHEN notification AND parent_tenant_id IS NULL AND tenant_id IS NULL THEN 'waiting_for_parent'
        WHEN notification AND parent_tenant_id IS DISTINCT FROM expected_tenant_id THEN 'parent_tenant_mismatch'
        WHEN tenant_id IS NULL THEN 'candidate'
        ELSE 'already_assigned'
    END AS backfill
    FROM business_rows
)
SELECT notification, deleted, owner_issue, parent_issue, backfill, count(*)
FROM classified GROUP BY notification, deleted, owner_issue, parent_issue, backfill;
