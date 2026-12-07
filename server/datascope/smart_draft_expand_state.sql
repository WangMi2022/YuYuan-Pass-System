-- Catalog-only v1 expansion check, executed after binding one schema. The Go
-- gate separately verifies single-column id primary keys and locks the tables.
WITH RECURSIVE relations AS (
    SELECT 'smart_drafts'::regclass::oid AS drafts,
           'sys_users'::regclass::oid AS users,
           (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = current_schema()) AS namespace
), related_relations(kind, rel) AS (
    SELECT 'draft', drafts FROM relations
    UNION
    SELECT 'user', users FROM relations
    UNION
    SELECT p.kind, i.inhrelid FROM related_relations p
      JOIN pg_catalog.pg_inherits i ON i.inhparent = p.rel
), attrs AS (
    SELECT r.kind, a.* FROM related_relations r
      JOIN pg_catalog.pg_attribute a ON a.attrelid = r.rel
    WHERE a.attnum > 0 AND NOT a.attisdropped
), tenant_columns AS (
    SELECT a.* FROM attrs a WHERE a.kind = 'draft' AND a.attname = 'tenant_id'
), reserved_constraint AS (
    SELECT c.* FROM relations r JOIN pg_catalog.pg_constraint c
      ON c.conrelid = r.drafts AND c.conname = 'fk_smart_drafts_tenant_user'
), reserved_index AS (
    -- A table, view, sequence or index on another table can occupy this name.
    SELECT c.oid FROM relations r JOIN pg_catalog.pg_class c
      ON c.relnamespace = r.namespace AND c.relname = 'idx_smart_drafts_tenant_user_id'
), fk_tree(oid) AS (
    SELECT c.oid FROM reserved_constraint c WHERE c.contype = 'f'
    UNION
    SELECT c.oid FROM fk_tree p JOIN pg_catalog.pg_constraint c ON c.conparentid = p.oid
), fk_constraints AS (
    SELECT c.* FROM fk_tree f JOIN pg_catalog.pg_constraint c ON c.oid = f.oid
), expected_ri(kind, rel, function_oid, trigger_type) AS (
    SELECT r.kind, r.rel, e.function_oid, e.trigger_type
    FROM related_relations r JOIN (VALUES
      ('draft', 'pg_catalog."RI_FKey_check_ins"()'::regprocedure::oid, 5),
      ('draft', 'pg_catalog."RI_FKey_check_upd"()'::regprocedure::oid, 17),
      ('user', 'pg_catalog."RI_FKey_restrict_del"()'::regprocedure::oid, 9),
      ('user', 'pg_catalog."RI_FKey_noaction_upd"()'::regprocedure::oid, 17)
    ) e(kind, function_oid, trigger_type) ON e.kind = r.kind
), ri_triggers AS (
    SELECT t.* FROM fk_tree f JOIN pg_catalog.pg_trigger t ON t.tgconstraint = f.oid
), index_tree(oid) AS (
    SELECT oid FROM reserved_index
    UNION
    SELECT i.inhrelid FROM index_tree p JOIN pg_catalog.pg_inherits i ON i.inhparent = p.oid
), tenant_dependent_indexes AS (
    SELECT i.* FROM tenant_columns t JOIN pg_catalog.pg_index i ON i.indrelid = t.attrelid
    WHERE t.attnum = ANY(i.indkey)
       OR ((i.indexprs IS NOT NULL OR i.indpred IS NOT NULL) AND (
           EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                   WHERE d.classid = 'pg_catalog.pg_class'::regclass AND d.objid = i.indexrelid
                     AND d.refclassid = 'pg_catalog.pg_class'::regclass
                     AND d.refobjid = t.attrelid AND d.refobjsubid = t.attnum)
           -- A whole-row expression can record only a table-level dependency.
           -- No-column expressions cannot prove independence from tenant; a
           -- record/polymorphic function can also hide whole-row use beside
           -- otherwise ordinary positive column dependencies.
           -- Pinned builtins need not appear in pg_depend. Inspect only the
           -- serialized catalog tree for a whole-row VAR, including mixed
           -- keys with independent positive-column dependencies.
           OR COALESCE(i.indexprs::text, '') ~ '[{]VAR[[:space:]][^{}]*:varattno[[:space:]]+0([[:space:]}])'
           OR COALESCE(i.indpred::text, '') ~ '[{]VAR[[:space:]][^{}]*:varattno[[:space:]]+0([[:space:]}])'
           OR NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                          WHERE d.classid = 'pg_catalog.pg_class'::regclass AND d.objid = i.indexrelid
                            AND d.refclassid = 'pg_catalog.pg_class'::regclass
                            AND d.refobjid = t.attrelid AND d.refobjsubid > 0)
           OR EXISTS (
               SELECT 1 FROM pg_catalog.pg_depend d
                 JOIN pg_catalog.pg_proc p ON d.refclassid = 'pg_catalog.pg_proc'::regclass AND p.oid = d.refobjid
                 JOIN pg_catalog.pg_class owner ON owner.oid = t.attrelid
               WHERE d.classid = 'pg_catalog.pg_class'::regclass AND d.objid = i.indexrelid
                 AND (owner.reltype = ANY(p.proargtypes) OR p.prorettype = owner.reltype
                      OR EXISTS (SELECT 1 FROM unnest(p.proargtypes) AS argument_type
                                 JOIN pg_catalog.pg_type ty ON ty.oid = argument_type WHERE ty.typtype = 'p'))
           )
       ))
), index_checks AS (
    SELECT i.indrelid, COALESCE(
        c.relkind IN ('i', 'I') AND c.relam = (SELECT oid FROM pg_catalog.pg_am WHERE amname = 'btree')
        AND i.indisvalid AND i.indisready AND i.indislive AND i.indimmediate
        AND NOT i.indisunique AND NOT i.indisprimary AND NOT i.indisexclusion
        AND NOT COALESCE((pg_catalog.to_jsonb(i)->>'indnullsnotdistinct')::boolean, false)
        AND i.indexprs IS NULL AND i.indpred IS NULL AND i.indnkeyatts = 3 AND i.indnatts = 3
        AND EXISTS (SELECT 1 FROM related_relations d WHERE d.kind = 'draft' AND d.rel = i.indrelid)
        AND ARRAY(SELECT a.attname::text FROM unnest(i.indkey) WITH ORDINALITY k(num, pos)
                  JOIN attrs a ON a.attrelid = i.indrelid AND a.attnum = k.num ORDER BY k.pos)
            = ARRAY['tenant_id', 'user_id', 'id']
        AND NOT EXISTS (SELECT 1 FROM unnest(i.indoption) AS option WHERE option <> 0)
        AND NOT EXISTS (SELECT 1 FROM unnest(i.indcollation) AS collation_oid WHERE collation_oid <> 0)
        AND (SELECT count(*) = 3 FROM unnest(i.indclass) AS class_oid
             JOIN pg_catalog.pg_opclass op ON op.oid = class_oid
             WHERE op.opcnamespace = 'pg_catalog'::regnamespace AND op.opcname = 'int8_ops'
               AND op.opcintype = 'pg_catalog.int8'::regtype AND op.opcdefault
               AND op.opcmethod = c.relam), false) AS matches
    FROM index_tree t JOIN pg_catalog.pg_class c ON c.oid = t.oid
      LEFT JOIN pg_catalog.pg_index i ON i.indexrelid = c.oid
), legacy_keys AS (
    SELECT
        -- Every descendant must be a declarative partition. Roots must refer
        -- to the bound schema, not a search_path fallback or a partition slice.
        NOT EXISTS (
            SELECT 1 FROM related_relations t JOIN pg_catalog.pg_class c ON c.oid = t.rel, relations r
            WHERE c.relkind NOT IN ('r', 'p')
               OR (t.rel IN (r.drafts, r.users) AND (c.relnamespace <> r.namespace
                   OR EXISTS (SELECT 1 FROM pg_catalog.pg_inherits i WHERE i.inhrelid = t.rel)))
               OR (t.rel NOT IN (r.drafts, r.users) AND NOT c.relispartition)
        )
        AND (SELECT count(*) FROM attrs a WHERE a.atttypid = 'pg_catalog.int8'::regtype AND a.attnotnull
               AND ((a.kind = 'draft' AND a.attname IN ('id', 'user_id')) OR (a.kind = 'user' AND a.attname = 'id')))
            = (SELECT sum(CASE WHEN kind = 'draft' THEN 2 ELSE 1 END) FROM related_relations)
        -- Unknown enabled application hooks can rewrite ownership or block
        -- legacy inserts. Replica-only hooks are conservatively rejected too.
        AND NOT EXISTS (SELECT 1 FROM related_relations r JOIN pg_catalog.pg_trigger t ON t.tgrelid = r.rel
                        WHERE NOT t.tgisinternal AND t.tgenabled <> 'D')
        AND NOT EXISTS (SELECT 1 FROM related_relations r JOIN pg_catalog.pg_rewrite w ON w.ev_class = r.rel
                        WHERE w.ev_enabled <> 'D') AS safe
)
SELECT CASE
    WHEN NOT EXISTS (SELECT 1 FROM tenant_columns)
      AND NOT EXISTS (SELECT 1 FROM reserved_constraint)
      AND NOT EXISTS (SELECT 1 FROM reserved_index) THEN 'unprepared'
    WHEN keys.safe
      AND (SELECT count(*) FROM tenant_columns t WHERE t.atttypid = 'pg_catalog.int8'::regtype
             AND NOT t.attnotnull AND NOT t.atthasdef AND t.attidentity = '' AND t.attgenerated = ''
             AND NOT EXISTS (
                 SELECT 1 FROM pg_catalog.pg_constraint c WHERE c.conrelid = t.attrelid AND c.contype = 'c'
                   AND (t.attnum = ANY(c.conkey) OR c.conkey IS NULL OR 0 = ANY(c.conkey))
             )) = (SELECT count(*) FROM related_relations WHERE kind = 'draft')
      AND (SELECT count(*) FROM attrs a WHERE a.kind = 'user' AND a.attname = 'tenant_id'
             AND a.atttypid = 'pg_catalog.int8'::regtype)
            = (SELECT count(*) FROM related_relations WHERE kind = 'user')
      -- Only the approved FK tree may constrain the new tenant attribute.
      -- Other organization constraints on sys_users are outside this check.
      AND NOT EXISTS (
          SELECT 1 FROM tenant_columns t JOIN pg_catalog.pg_constraint c ON c.conrelid = t.attrelid
          WHERE c.contype IN ('f', 'u', 'x') AND NOT EXISTS (SELECT 1 FROM fk_tree f WHERE f.oid = c.oid)
            AND (t.attnum = ANY(c.conkey)
                 OR EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                            WHERE d.classid = 'pg_catalog.pg_constraint'::regclass AND d.objid = c.oid
                              AND d.refclassid = 'pg_catalog.pg_class'::regclass
                              AND d.refobjid = t.attrelid AND d.refobjsubid = t.attnum)
                 OR EXISTS (SELECT 1 FROM tenant_dependent_indexes i WHERE i.indexrelid = c.conindid))
      )
      -- Additional plain nonunique query indexes are harmless to legacy NULL
      -- writes. Tenant-dependent uniqueness, exclusion, expressions or filters
      -- can impose a new write contract and are not adopted by this migration.
      AND NOT EXISTS (
          SELECT 1 FROM tenant_dependent_indexes i
          WHERE NOT EXISTS (SELECT 1 FROM index_tree expected WHERE expected.oid = i.indexrelid)
            AND (i.indisunique OR i.indisexclusion OR i.indexprs IS NOT NULL OR i.indpred IS NOT NULL)
      )
      AND (SELECT count(*) = 1 AND bool_and(c.contype = 'f' AND c.confrelid = r.users
                 AND c.connamespace = r.namespace AND c.conparentid = 0)
           FROM reserved_constraint c, relations r)
      AND NOT EXISTS (
          SELECT 1 FROM fk_constraints c WHERE NOT (
              c.contype = 'f' AND c.convalidated AND NOT c.condeferrable AND NOT c.condeferred
              AND COALESCE((pg_catalog.to_jsonb(c)->>'conenforced')::boolean, true)
              AND c.confmatchtype = 's' AND c.confupdtype = 'a' AND c.confdeltype = 'r'
              AND EXISTS (SELECT 1 FROM related_relations d WHERE d.kind = 'draft' AND d.rel = c.conrelid)
              AND EXISTS (SELECT 1 FROM related_relations u WHERE u.kind = 'user' AND u.rel = c.confrelid)
              AND ARRAY(SELECT a.attname::text FROM unnest(c.conkey) WITH ORDINALITY k(num, pos)
                        JOIN attrs a ON a.attrelid = c.conrelid AND a.attnum = k.num ORDER BY k.pos)
                    = ARRAY['tenant_id', 'user_id']
              AND ARRAY(SELECT a.attname::text FROM unnest(c.confkey) WITH ORDINALITY k(num, pos)
                        JOIN attrs a ON a.attrelid = c.confrelid AND a.attnum = k.num ORDER BY k.pos)
                    = ARRAY['tenant_id', 'id']
              AND EXISTS (SELECT 1 FROM pg_catalog.pg_index i WHERE i.indexrelid = c.conindid
                            AND i.indisunique AND i.indisvalid AND i.indisready AND i.indislive AND i.indimmediate)
          )
      )
      -- Check every RI trigger, including duplicate check-trigger clones on
      -- referencing partitions, and require both events at every tree node.
      AND NOT EXISTS (
          SELECT 1 FROM ri_triggers t WHERE NOT (
              t.tgisinternal AND t.tgenabled IN ('O', 'A') AND NOT t.tgdeferrable AND NOT t.tginitdeferred
              AND cardinality(t.tgattr) = 0 AND octet_length(t.tgargs) = 0 AND t.tgqual IS NULL
              AND t.tgoldtable IS NULL AND t.tgnewtable IS NULL
              AND EXISTS (SELECT 1 FROM expected_ri e WHERE e.rel = t.tgrelid AND e.function_oid = t.tgfoid
                            AND e.trigger_type = t.tgtype
                            AND EXISTS (SELECT 1 FROM related_relations other
                                        WHERE other.kind <> e.kind AND other.rel = t.tgconstrrelid))
          )
      )
      AND NOT EXISTS (SELECT 1 FROM expected_ri e WHERE NOT EXISTS (
          SELECT 1 FROM ri_triggers t WHERE t.tgrelid = e.rel AND t.tgfoid = e.function_oid AND t.tgtype = e.trigger_type
      ))
      AND (SELECT count(*) = 1 FROM reserved_index)
      AND EXISTS (SELECT 1 FROM index_checks i, relations r WHERE i.indrelid = r.drafts AND i.matches)
      AND NOT EXISTS (SELECT 1 FROM index_checks WHERE NOT matches)
      AND (SELECT count(*) FROM index_checks) = (SELECT count(*) FROM related_relations WHERE kind = 'draft')
      AND NOT EXISTS (SELECT 1 FROM related_relations d WHERE d.kind = 'draft'
                      AND NOT EXISTS (SELECT 1 FROM index_checks i WHERE i.indrelid = d.rel))
      THEN 'expanded'
    ELSE 'partial'
END AS state, keys.safe AS legacy_keys_safe
FROM legacy_keys keys;
