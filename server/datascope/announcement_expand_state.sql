-- Catalog-only v1 contract. This command supports ordinary permanent tables
-- only; partitions and inheritance are rejected rather than partially checked.
WITH roots(kind, name) AS (VALUES
    ('a','gva_announcements_info'), ('r','gva_announcement_reads'),
    ('u','sys_users'), ('d','sys_departments'), ('t','sys_tenants'),
    ('m','sys_user_departments'), ('auth','sys_authorities')
), relations AS (
    SELECT r.kind, c.* FROM roots r JOIN pg_catalog.pg_class c ON c.relname=r.name
      AND c.relnamespace=pg_catalog.current_schema()::regnamespace
), attrs AS (
    SELECT r.kind,a.* FROM relations r JOIN pg_catalog.pg_attribute a ON a.attrelid=r.oid
    WHERE a.attnum>0 AND NOT a.attisdropped
), ownership(kind, name) AS (VALUES ('a','tenant_id'),('a','department_id'),('a','created_by'),('r','tenant_id')
), owner_attrs AS (
    SELECT a.* FROM ownership e JOIN attrs a ON a.kind=e.kind AND a.attname=e.name
), index_specs(kind, name, cols, is_unique) AS (VALUES
    ('a','uq_gva_announcements_tenant_id',ARRAY['tenant_id','id'],true),
    ('a','idx_gva_announcements_tenant_department_id',ARRAY['tenant_id','department_id','id'],false),
    ('r','idx_gva_announcement_reads_tenant_user_announcement',ARRAY['tenant_id','user_id','announcement_id'],false),
    ('r','idx_gva_announcement_reads_tenant_announcement',ARRAY['tenant_id','announcement_id'],false)
), fk_specs(kind, name, target, cols, match_type) AS (VALUES
    ('a','fk_gva_announcements_tenant_department','d',ARRAY['tenant_id','department_id'],'f'),
    ('a','fk_gva_announcements_tenant_creator','u',ARRAY['tenant_id','created_by'],'s'),
    ('r','fk_gva_announcement_reads_tenant_announcement','a',ARRAY['tenant_id','announcement_id'],'s'),
    ('r','fk_gva_announcement_reads_tenant_user','u',ARRAY['tenant_id','user_id'],'s')
), constraint_names(name) AS (
    SELECT name FROM fk_specs UNION ALL SELECT 'ck_gva_announcements_creator_tenant'
), reserved_constraints AS (
    SELECT c.* FROM pg_catalog.pg_constraint c JOIN constraint_names e ON e.name=c.conname
    WHERE c.connamespace=pg_catalog.current_schema()::regnamespace
), reserved_indexes AS (
    SELECT c.* FROM pg_catalog.pg_class c JOIN index_specs e ON e.name=c.relname
    WHERE c.relnamespace=pg_catalog.current_schema()::regnamespace
), indexes AS (
    SELECT r.kind,i.*,c.relname,c.relkind,c.relam,
        ARRAY(SELECT a.attname::text FROM unnest(i.indkey) WITH ORDINALITY k(num,pos)
              JOIN attrs a ON a.attrelid=i.indrelid AND a.attnum=k.num ORDER BY k.pos) AS cols
    FROM relations r JOIN pg_catalog.pg_index i ON i.indrelid=r.oid
    JOIN pg_catalog.pg_class c ON c.oid=i.indexrelid
), plain_indexes AS (
    SELECT i.*, COALESCE(
        i.relkind='i' AND i.relam=(SELECT oid FROM pg_catalog.pg_am WHERE amname='btree')
        AND i.indisvalid AND i.indisready AND i.indislive AND i.indimmediate
        AND NOT i.indisexclusion
        AND NOT COALESCE((pg_catalog.to_jsonb(i)->>'indnullsnotdistinct')::boolean,false)
        AND i.indexprs IS NULL AND i.indpred IS NULL AND i.indnkeyatts=i.indnatts
        AND cardinality(i.cols)=i.indnatts
        AND NOT EXISTS (SELECT 1 FROM unnest(i.indoption) opt WHERE opt<>0)
        AND NOT EXISTS (SELECT 1 FROM unnest(i.indcollation) coll WHERE coll<>0)
        AND (SELECT count(*)=i.indnatts FROM unnest(i.indclass) opoid
             JOIN pg_catalog.pg_opclass op ON op.oid=opoid
             JOIN pg_catalog.pg_opfamily family ON family.oid=op.opcfamily
             WHERE op.opcnamespace='pg_catalog'::regnamespace AND op.opcname='int8_ops'
               AND op.opcintype='pg_catalog.int8'::regtype AND op.opcdefault AND op.opcmethod=i.relam
               AND family.opfnamespace='pg_catalog'::regnamespace AND family.opfname='integer_ops' AND family.opfmethod=i.relam),false) AS exact_bigint
    FROM indexes i
), expected_indexes AS (
    SELECT e.*,i.indexrelid FROM index_specs e JOIN plain_indexes i ON i.relname=e.name AND i.kind=e.kind
    WHERE i.exact_bigint AND NOT i.indisprimary AND i.indisunique=e.is_unique AND i.cols=e.cols
), fks AS (
    SELECT e.kind,e.name,e.target,e.cols,e.match_type,c.*,s.oid AS source_oid,d.oid AS target_oid,
      COALESCE(c.contype='f' AND c.conrelid=s.oid AND c.confrelid=d.oid
        AND c.connamespace=s.relnamespace AND c.conparentid=0 AND c.conislocal AND c.coninhcount=0
        AND c.convalidated AND NOT c.condeferrable AND NOT c.condeferred
        AND COALESCE((pg_catalog.to_jsonb(c)->>'conenforced')::boolean,true)
        AND c.confmatchtype::text=e.match_type AND c.confupdtype='a' AND c.confdeltype='r'
        AND ARRAY(SELECT a.attname::text FROM unnest(c.conkey) WITH ORDINALITY k(num,pos)
                  JOIN attrs a ON a.attrelid=c.conrelid AND a.attnum=k.num ORDER BY k.pos)=e.cols
        AND ARRAY(SELECT a.attname::text FROM unnest(c.confkey) WITH ORDINALITY k(num,pos)
                  JOIN attrs a ON a.attrelid=c.confrelid AND a.attnum=k.num ORDER BY k.pos)=ARRAY['tenant_id','id']
        AND EXISTS (SELECT 1 FROM plain_indexes i WHERE i.indexrelid=c.conindid
                    AND i.exact_bigint AND i.indisunique AND i.cols=ARRAY['tenant_id','id']),false) AS matches
    FROM fk_specs e JOIN relations s ON s.kind=e.kind JOIN relations d ON d.kind=e.target
    LEFT JOIN reserved_constraints c ON c.conname=e.name
), expected_ri AS (
    SELECT f.oid AS constraint_oid, f.source_oid AS rel, f.target_oid AS other, e.function_oid, e.trigger_type
    FROM fks f CROSS JOIN (VALUES
      ('pg_catalog."RI_FKey_check_ins"()'::regprocedure::oid,5),
      ('pg_catalog."RI_FKey_check_upd"()'::regprocedure::oid,17)
    ) e(function_oid,trigger_type)
    UNION ALL
    SELECT f.oid,f.target_oid,f.source_oid,e.function_oid,e.trigger_type
    FROM fks f CROSS JOIN (VALUES
      ('pg_catalog."RI_FKey_restrict_del"()'::regprocedure::oid,9),
      ('pg_catalog."RI_FKey_noaction_upd"()'::regprocedure::oid,17)
    ) e(function_oid,trigger_type)
), ri_triggers AS (
    SELECT t.* FROM fks f JOIN pg_catalog.pg_trigger t ON t.tgconstraint=f.oid
), expected_check AS (
    SELECT c.oid FROM reserved_constraints c JOIN relations r ON r.kind='a' AND r.oid=c.conrelid
    WHERE c.conname='ck_gva_announcements_creator_tenant' AND c.contype='c'
      AND c.convalidated AND NOT c.condeferrable AND NOT c.condeferred
      AND COALESCE((pg_catalog.to_jsonb(c)->>'conenforced')::boolean,true)
      AND c.conislocal AND c.coninhcount=0 AND NOT c.connoinherit
      AND pg_catalog.pg_get_expr(c.conbin,c.conrelid)='((created_by IS NULL) OR (tenant_id IS NOT NULL))'
), legacy_checks AS (
    SELECT c.* FROM relations r JOIN pg_catalog.pg_constraint c ON c.conrelid=r.oid
    WHERE r.kind IN ('a','r') AND c.contype='c' AND c.conname<>'ck_gva_announcements_creator_tenant'
), legacy AS (
    SELECT (SELECT count(*)=7 FROM relations)
      AND NOT EXISTS (SELECT 1 FROM relations r WHERE r.relkind<>'r' OR r.relpersistence<>'p' OR r.relispartition
        OR EXISTS (SELECT 1 FROM pg_catalog.pg_inherits i WHERE i.inhparent=r.oid OR i.inhrelid=r.oid))
      AND NOT EXISTS (SELECT 1 FROM (VALUES
          ('a','id',true),('a','user_id',false),('r','id',true),('r','user_id',true),('r','announcement_id',true),
          ('u','id',true),('u','tenant_id',false),('u','primary_department_id',false),
          ('d','id',true),('d','tenant_id',true),('t','id',true),
          ('m','tenant_id',true),('m','user_id',true),('m','department_id',true),('auth','authority_id',true)
        ) needed(kind,name,non_null) WHERE NOT EXISTS (SELECT 1 FROM attrs a
          WHERE a.kind=needed.kind AND a.attname=needed.name AND a.atttypid='pg_catalog.int8'::regtype
            AND a.attnotnull=needed.non_null AND a.attgenerated=''))
      AND EXISTS (SELECT 1 FROM attrs a WHERE a.kind='auth' AND a.attname='data_scope')
      AND NOT EXISTS (SELECT 1 FROM (VALUES ('a'),('r'),('u'),('d'),('t')) needed(kind)
        WHERE NOT EXISTS (SELECT 1 FROM plain_indexes i WHERE i.kind=needed.kind AND i.indisprimary
                          AND i.indisunique AND i.cols=ARRAY['id'] AND i.exact_bigint))
      AND EXISTS (SELECT 1 FROM plain_indexes i WHERE i.kind='r' AND i.relname='idx_announcement_user_read'
        AND i.exact_bigint AND i.indisunique AND NOT i.indisprimary AND i.cols=ARRAY['user_id','announcement_id'])
      AND NOT EXISTS (SELECT 1 FROM (VALUES ('u'),('d')) needed(kind)
        WHERE NOT EXISTS (SELECT 1 FROM plain_indexes i WHERE i.kind=needed.kind
                          AND i.indisunique AND i.cols=ARRAY['tenant_id','id'] AND i.exact_bigint))
      AND NOT EXISTS (SELECT 1 FROM relations r JOIN pg_catalog.pg_trigger t ON t.tgrelid=r.oid
                      WHERE NOT t.tgisinternal AND t.tgenabled<>'D')
      AND NOT EXISTS (SELECT 1 FROM relations r JOIN pg_catalog.pg_rewrite w ON w.ev_class=r.oid WHERE w.ev_enabled<>'D')
      -- Do not adopt business expressions/partial indexes that hide whole-row
      -- dependence when newly added attributes change that row's shape.
      AND NOT EXISTS (SELECT 1 FROM indexes i WHERE i.kind IN ('a','r') AND (i.indexprs IS NOT NULL OR i.indpred IS NOT NULL))
      AND NOT EXISTS (SELECT 1 FROM attrs a WHERE a.kind IN ('a','r') AND a.attgenerated<>'')
      AND NOT EXISTS (SELECT 1 FROM legacy_checks c WHERE
        EXISTS (SELECT 1 FROM owner_attrs a WHERE a.attrelid=c.conrelid AND a.attnum=ANY(c.conkey))
        OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.conbin::text,'[{]([A-Z][A-Z0-9_]*)[[:space:]]','g') token(parts)
                   WHERE token.parts[1] NOT IN ('VAR','CONST','OPEXPR','BOOLEXPR','NULLTEST','BOOLEANTEST','RELABELTYPE'))
        OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.conbin::text,':(vartype|consttype|opresulttype|resulttype)[[:space:]]+([0-9]+)','g') token(parts)
                   LEFT JOIN pg_catalog.pg_type t ON t.oid=token.parts[2]::oid
                   WHERE t.oid IS NULL OR t.oid>=16384::oid OR t.typnamespace<>'pg_catalog'::regnamespace
                     OR t.typtype<>'b' OR t.typelem<>0 OR t.typrelid<>0)
        OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.conbin::text,':opno[[:space:]]+([0-9]+)','g') token(parts)
                   LEFT JOIN pg_catalog.pg_operator o ON o.oid=token.parts[1]::oid
                   LEFT JOIN pg_catalog.pg_proc p ON p.oid=o.oprcode
                   WHERE o.oid IS NULL OR o.oid>=16384::oid OR o.oprnamespace<>'pg_catalog'::regnamespace
                     OR p.oid IS NULL OR p.oid>=16384::oid OR p.pronamespace<>'pg_catalog'::regnamespace OR p.provolatile<>'i')
        OR EXISTS (SELECT 1 FROM pg_catalog.regexp_matches(c.conbin::text,':opfuncid[[:space:]]+([0-9]+)','g') token(parts)
                   LEFT JOIN pg_catalog.pg_proc p ON p.oid=token.parts[1]::oid
                   WHERE token.parts[1]::oid<>0 AND (p.oid IS NULL OR p.oid>=16384::oid
                     OR p.pronamespace<>'pg_catalog'::regnamespace OR p.provolatile<>'i'))
        OR EXISTS (SELECT 1 FROM pg_catalog.pg_depend dep WHERE dep.classid='pg_catalog.pg_constraint'::regclass
                   AND dep.objid=c.oid AND dep.deptype='n' AND NOT
                     (dep.refclassid='pg_catalog.pg_class'::regclass AND dep.refobjid=c.conrelid AND dep.refobjsubid>0))
        OR c.conbin::text ~ '[{]VAR[[:space:]][^{}]*:varattno[[:space:]]+0([[:space:]}])'
      ) AS safe
)
SELECT CASE
  WHEN NOT EXISTS (SELECT 1 FROM owner_attrs) AND NOT EXISTS (SELECT 1 FROM reserved_constraints)
    AND NOT EXISTS (SELECT 1 FROM reserved_indexes) THEN 'unprepared'
  WHEN (SELECT count(*)=4 FROM owner_attrs a WHERE a.atttypid='pg_catalog.int8'::regtype
          AND NOT a.attnotnull AND NOT a.atthasdef AND a.attidentity='' AND a.attgenerated='')
    AND (SELECT count(*)=4 FROM expected_indexes)
    AND (SELECT count(*)=4 FROM reserved_indexes)
    AND (SELECT count(*)=5 FROM reserved_constraints)
    AND (SELECT count(*)=4 AND bool_and(matches) FROM fks)
    AND (SELECT count(*)=1 FROM expected_check)
    AND (SELECT count(*)=16 FROM ri_triggers)
    AND NOT EXISTS (SELECT 1 FROM ri_triggers t WHERE NOT (
        t.tgisinternal AND t.tgenabled IN ('O','A') AND NOT t.tgdeferrable AND NOT t.tginitdeferred
        AND cardinality(t.tgattr)=0 AND octet_length(t.tgargs)=0 AND t.tgqual IS NULL
        AND t.tgoldtable IS NULL AND t.tgnewtable IS NULL
        AND EXISTS (SELECT 1 FROM expected_ri e WHERE e.constraint_oid=t.tgconstraint AND e.rel=t.tgrelid
                    AND e.other=t.tgconstrrelid AND e.function_oid=t.tgfoid AND e.trigger_type=t.tgtype)))
    AND NOT EXISTS (SELECT 1 FROM expected_ri e WHERE NOT EXISTS (
        SELECT 1 FROM ri_triggers t WHERE t.tgconstraint=e.constraint_oid AND t.tgrelid=e.rel
          AND t.tgconstrrelid=e.other AND t.tgfoid=e.function_oid AND t.tgtype=e.trigger_type))
    AND NOT EXISTS (SELECT 1 FROM owner_attrs a JOIN pg_catalog.pg_constraint c ON c.conrelid=a.attrelid
        WHERE a.attnum=ANY(c.conkey) AND c.contype IN ('f','u','x','c')
          AND NOT EXISTS (SELECT 1 FROM reserved_constraints e WHERE e.oid=c.oid))
    AND NOT EXISTS (SELECT 1 FROM owner_attrs a JOIN plain_indexes i ON i.indrelid=a.attrelid
        WHERE a.attnum=ANY(i.indkey) AND (NOT i.exact_bigint OR i.indisunique OR i.indisexclusion)
          AND NOT EXISTS (SELECT 1 FROM expected_indexes e WHERE e.indexrelid=i.indexrelid))
    THEN 'expanded'
  ELSE 'partial'
END AS state, legacy.safe FROM legacy;
