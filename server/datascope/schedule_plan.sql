-- Return aggregated buckets, never business records or their identifiers.
WITH owner_organization AS (
    %s
), owners AS (
    SELECT u.id, CASE
        WHEN u.deleted_at IS NOT NULL THEN 'deleted_user'
        WHEN u.enable IS DISTINCT FROM 1 THEN 'inactive_user'
        ELSE COALESCE(o.issue, 'organization_unverified')
    END AS issue
    FROM sys_users u LEFT JOIN owner_organization o ON o.id = u.id
), schedules AS (
    SELECT s.deleted_at IS NOT NULL AS deleted, CASE
        WHEN COALESCE(s.user_id, 0) <= 0 THEN 'invalid_user_id'
        WHEN o.id IS NULL THEN 'missing_user'
        ELSE o.issue
    END AS owner_issue
    FROM work_schedules s LEFT JOIN owners o ON o.id = s.user_id
), notifications AS (
    SELECT n.deleted_at IS NOT NULL AS deleted, CASE
        WHEN COALESCE(n.user_id, 0) <= 0 THEN 'invalid_user_id'
        WHEN o.id IS NULL THEN 'missing_user'
        ELSE o.issue
    END AS owner_issue, CASE
        WHEN COALESCE(n.schedule_id, 0) <= 0 THEN 'invalid_schedule_id'
        WHEN s.id IS NULL THEN 'missing_schedule'
        WHEN s.deleted_at IS NOT NULL THEN 'deleted_schedule'
        WHEN s.user_id IS DISTINCT FROM n.user_id THEN 'owner_mismatch'
        ELSE ''
    END AS parent_issue
    FROM work_schedule_notifications n
    LEFT JOIN owners o ON o.id = n.user_id
    LEFT JOIN work_schedules s ON s.id = n.schedule_id
)
SELECT false, deleted, owner_issue, '' AS parent_issue, count(*)
FROM schedules GROUP BY deleted, owner_issue
UNION ALL
SELECT true, deleted, owner_issue, parent_issue, count(*)
FROM notifications GROUP BY deleted, owner_issue, parent_issue;
