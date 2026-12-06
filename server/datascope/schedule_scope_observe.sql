-- Gross row eligibility, not request traffic, recurrence expansion, or pages.
-- The shared actor query returns enabled, non-deleted users, including those
-- with an invalid organization, so it does not prematurely narrow the baseline.
WITH actors AS (
    %s
), legacy AS (
    SELECT false AS notification, false AS unread, s.id AS schedule_id,
           a.issue AS organization_issue, a.tenant_id AS actor_tenant_id, s.tenant_id,
           NULL::bigint AS parent_tenant_id
    FROM work_schedules s JOIN actors a ON a.id = s.user_id
    WHERE s.deleted_at IS NULL AND a.id > 0
    UNION ALL
    -- Match the inbox's owner-only predicate before adding the tenant check.
    SELECT true, n.read_at IS NULL, n.schedule_id, a.issue, a.tenant_id, n.tenant_id, p.tenant_id
    FROM work_schedule_notifications n
    JOIN work_schedules p ON p.id = n.schedule_id AND p.user_id = n.user_id AND p.deleted_at IS NULL
    JOIN actors a ON a.id = n.user_id
    WHERE n.deleted_at IS NULL AND a.id > 0
), classified AS (
    SELECT notification, unread, CASE
        WHEN organization_issue <> '' THEN organization_issue
        WHEN schedule_id <= 0 THEN 'invalid_schedule_id'
        WHEN tenant_id IS NOT NULL AND tenant_id IS DISTINCT FROM actor_tenant_id THEN 'tenant_mismatch'
        WHEN notification AND parent_tenant_id IS NOT NULL
            AND parent_tenant_id IS DISTINCT FROM actor_tenant_id THEN 'parent_tenant_mismatch'
        WHEN tenant_id IS NULL THEN 'missing_tenant'
        WHEN notification AND parent_tenant_id IS NULL THEN 'missing_parent_tenant'
        ELSE ''
    END AS reason
    FROM legacy
)
SELECT notification, reason, count(*), count(*) FILTER (WHERE unread)
FROM classified GROUP BY notification, reason
