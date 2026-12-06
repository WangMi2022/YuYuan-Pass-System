-- Evaluate the v1 expansion from catalog metadata, without reading business rows.
WITH RECURSIVE relations AS (
    SELECT 'work_schedules'::regclass::oid AS schedules,
           'work_schedule_notifications'::regclass::oid AS notifications,
           'sys_users'::regclass::oid AS users
), attrs AS (
    SELECT a.* FROM relations r JOIN pg_catalog.pg_attribute a
      ON a.attrelid IN (r.schedules, r.notifications, r.users)
    WHERE a.attnum > 0 AND NOT a.attisdropped
), tenant_relations(rel) AS (
    SELECT unnest(ARRAY[r.schedules, r.notifications]) FROM relations r
    UNION ALL
    SELECT i.inhrelid FROM tenant_relations p JOIN pg_catalog.pg_inherits i ON i.inhparent = p.rel
), tenant_columns AS (
    SELECT a.* FROM tenant_relations r JOIN pg_catalog.pg_attribute a ON a.attrelid = r.rel
    WHERE a.attname = 'tenant_id' AND a.attnum > 0 AND NOT a.attisdropped
), required AS (
    SELECT e.* FROM relations r CROSS JOIN LATERAL (VALUES
      ('uq_work_schedules_tenant_id_user', r.schedules, 'u', ARRAY['tenant_id', 'id', 'user_id'], NULL::oid, NULL::text[]),
      ('fk_work_schedules_tenant_user', r.schedules, 'f', ARRAY['tenant_id', 'user_id'], r.users, ARRAY['tenant_id', 'id']),
      ('fk_work_schedule_notifications_tenant_parent', r.notifications, 'f', ARRAY['tenant_id', 'schedule_id', 'user_id'], r.schedules, ARRAY['tenant_id', 'id', 'user_id'])
    ) e(name, rel, kind, cols, target_rel, target_cols)
), fk_constraints(root_oid, constraint_oid) AS (
    SELECT c.oid, c.oid FROM required e JOIN pg_catalog.pg_constraint c
      ON c.conrelid = e.rel AND c.conname = e.name WHERE e.kind = 'f' AND c.contype = 'f'
    UNION ALL
    SELECT f.root_oid, c.oid FROM fk_constraints f JOIN pg_catalog.pg_constraint c ON c.conparentid = f.constraint_oid
), found_constraints AS (
    SELECT c.contype::text = e.kind AND c.convalidated AND NOT c.condeferrable
        AND COALESCE((pg_catalog.to_jsonb(c)->>'conenforced')::boolean, true)
        AND ARRAY(SELECT a.attname::text FROM unnest(c.conkey) WITH ORDINALITY k(num, pos)
              JOIN attrs a ON a.attrelid = c.conrelid AND a.attnum = k.num ORDER BY k.pos) = e.cols
        AND CASE WHEN e.kind = 'u' THEN EXISTS (
              SELECT 1 FROM pg_catalog.pg_index i WHERE i.indexrelid = c.conindid
                AND i.indisunique AND i.indisvalid AND i.indimmediate AND i.indpred IS NULL
            ) ELSE c.confrelid = e.target_rel AND c.confmatchtype = 's'
                AND c.confupdtype = 'a' AND c.confdeltype = 'r'
                AND ARRAY(SELECT a.attname::text FROM unnest(c.confkey) WITH ORDINALITY k(num, pos)
                      JOIN attrs a ON a.attrelid = c.confrelid AND a.attnum = k.num ORDER BY k.pos) = e.target_cols
                -- Validated FKs can still have their RI triggers disabled.
                -- Include the four standard triggers and any partition clones.
                AND (SELECT count(*) >= 4 AND bool_and(t.tgenabled IN ('O', 'A'))
                     FROM fk_constraints f JOIN pg_catalog.pg_trigger t ON t.tgconstraint = f.constraint_oid
                     WHERE f.root_oid = c.oid AND t.tgisinternal)
            END AS matches
    FROM required e JOIN pg_catalog.pg_constraint c ON c.conrelid = e.rel AND c.conname = e.name
), legacy_keys AS (
    SELECT count(*) = 3 AS not_null FROM attrs a, relations r WHERE a.attnotnull AND (
      (a.attrelid = r.schedules AND a.attname = 'user_id') OR
      (a.attrelid = r.notifications AND a.attname IN ('user_id', 'schedule_id'))
    )
)
SELECT CASE
    WHEN NOT EXISTS (SELECT 1 FROM tenant_columns) AND NOT EXISTS (SELECT 1 FROM found_constraints)
      AND to_regclass('uq_work_schedules_tenant_id_user') IS NULL THEN 'unprepared'
    WHEN keys.not_null AND (
      SELECT count(*) FROM tenant_columns t WHERE t.atttypid = 'pg_catalog.int8'::regtype
        AND NOT t.attnotnull AND NOT t.atthasdef AND t.attidentity = '' AND t.attgenerated = ''
        -- A custom CHECK may block a legacy NULL insert even when NOT VALID.
        AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint c
                        WHERE c.conrelid = t.attrelid AND c.contype = 'c' AND t.attnum = ANY(c.conkey))
    ) = (SELECT count(*) FROM tenant_relations)
      AND (SELECT count(*) FROM found_constraints WHERE matches) = 3 THEN 'expanded'
    ELSE 'partial'
END, keys.not_null FROM legacy_keys keys;
