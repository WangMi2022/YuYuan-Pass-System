package service

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	commonRequest "github.com/WangMi2022/mit-assets-admin/server/model/common/request"
	smartModel "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSmartDraftTenantReadPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	const schema = "scope_smart_draft_read"
	cfg.RuntimeParams["search_path"] = schema
	cfg.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	cfg.StatementCacheCapacity = 512
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	activeT := t
	exec := func(query string, args ...any) {
		activeT.Helper()
		if _, err := pool.ExecContext(ctx, query, args...); err != nil {
			activeT.Fatal(err)
		}
	}
	scalar := func(query string) string {
		activeT.Helper()
		var value string
		if err := pool.QueryRowContext(ctx, query).Scan(&value); err != nil {
			activeT.Fatal(err)
		}
		return value
	}
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	orm = orm.WithContext(ctx)
	previous := global.MAA_DB
	global.MAA_DB = orm
	t.Cleanup(func() { global.MAA_DB = previous })
	t.Setenv("MAA_SMART_DRAFT_TENANT_READ", " TrUe ")
	partitionedDrafts := false
	fixture := func(t *testing.T, expanded bool) {
		activeT = t
		t.Helper()
		exec(`DROP SCHEMA IF EXISTS scope_smart_draft_read CASCADE; CREATE SCHEMA scope_smart_draft_read;
   CREATE TABLE sys_users(id bigint PRIMARY KEY,deleted_at timestamptz,enable integer NOT NULL,authority_id bigint);
   CREATE TABLE sys_authorities(authority_id bigint PRIMARY KEY,deleted_at timestamptz);
   INSERT INTO sys_users VALUES(7,NULL,1,888),(8,NULL,1,888),(9,NULL,1,888);
   INSERT INTO sys_authorities VALUES(888,NULL)`)
		if err := orm.AutoMigrate(&smartModel.SmartDraft{}); err != nil {
			t.Fatal(err)
		}
		if partitionedDrafts {
			exec(`ALTER TABLE smart_drafts RENAME TO reader_unpartitioned;
CREATE TABLE smart_drafts (LIKE reader_unpartitioned INCLUDING DEFAULTS INCLUDING GENERATED) PARTITION BY RANGE(id);
ALTER TABLE smart_drafts ADD PRIMARY KEY(id);
CREATE TABLE smart_drafts_low PARTITION OF smart_drafts FOR VALUES FROM (MINVALUE) TO (1000);
CREATE TABLE smart_drafts_high PARTITION OF smart_drafts FOR VALUES FROM (1000) TO (MAXVALUE);
DROP TABLE reader_unpartitioned CASCADE`)
		}
		if !expanded {
			return
		}
		if _, err := datascope.Bootstrap(ctx, pool, cfg.Database); err != nil {
			t.Fatal(err)
		}
		if _, err := datascope.ExpandSmartDraft(ctx, pool, cfg.Database, schema); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO sys_tenants(id,code,name) VALUES(20,'reader','fixture');
   INSERT INTO sys_departments(id,tenant_id,code,name,path) VALUES(200,20,'root','reader root','/');
   DELETE FROM sys_user_departments WHERE user_id IN(7,8);
   UPDATE sys_users SET tenant_id=20,primary_department_id=200 WHERE id IN(7,8);
   INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(20,7,200,true),(20,8,200,true);
   UPDATE sys_authorities SET data_scope='all' WHERE authority_id=888`)
	}
	seed := func() {
		exec(`INSERT INTO smart_drafts(id,created_at,updated_at,user_id,dedup_key,draft_type,source_id,status,payload,confidence,expires_at,last_error,tenant_id) VALUES
   (10,'2025-01-01','2025-01-02',7,'reader-own','schedule',705,'accepted','{"title":"private fixture","flag":true}',0.8123,'2000-01-01','preserved fixture error',20),
   (11,'2025-01-02','2025-01-03',7,NULL,'operation',706,'discarded','{"other":"fixture"}',0.6,NULL,'',20),
   (12,'2025-01-03','2025-01-03',8,NULL,'schedule',0,'draft','{}',0,NULL,'',20),
   (13,'2025-01-04','2025-01-04',7,NULL,'schedule',0,'draft','{}',0,NULL,'',NULL),
   (15,'2025-01-06','2025-01-06',7,NULL,'schedule',0,'draft','{}',0,NULL,'',20);
   UPDATE smart_drafts SET deleted_at='2025-01-07' WHERE id=15;
   SET session_replication_role=replica;
   INSERT INTO smart_drafts(id,created_at,user_id,draft_type,status,payload,tenant_id) VALUES(14,'2025-01-05',7,'schedule','draft','{}',1);
   SET session_replication_role=origin`)
	}
	ids := func(rows []smartModel.SmartDraft) []uint {
		out := make([]uint, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	requireError := func(t *testing.T, user uint) {
		t.Helper()
		if rows, err := Smart.Drafts(user, ""); err == nil || rows != nil {
			t.Errorf("unsafe list returned rows: %+v, %v", rows, err)
		}
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		if rows, total, err := Smart.DraftPage(user, "", &page); err == nil || rows != nil || total != 0 {
			t.Errorf("unsafe page returned partial data: %+v, %d, %v", rows, total, err)
		}
	}
	_ = requireError
	t.Run("self and current tenant preserve all fields despite role all status and expiry", func(t *testing.T) {
		fixture(t, true)
		seed()
		before := scalar(`SELECT jsonb_agg(to_jsonb(d) ORDER BY id)::text FROM smart_drafts d`)
		rows, err := Smart.Drafts(7, "")
		if err != nil || !slices.Equal(ids(rows), []uint{11, 10}) {
			t.Fatalf("expected exactly current-tenant self drafts: %v, %v", ids(rows), err)
		}
		own := rows[1]
		if own.UserID != 7 || own.DedupKey == nil || *own.DedupKey != "reader-own" || own.DraftType != "schedule" || own.SourceID != 705 || own.Status != "accepted" || own.Payload["title"] != "private fixture" || own.Payload["flag"] != true || own.Confidence != 0.8123 || own.ExpiresAt == nil || own.ExpiresAt.Year() != 2000 || own.LastError != "preserved fixture error" || own.CreatedAt.Year() != 2025 || own.UpdatedAt.Day() != 2 || own.DeletedAt.Valid {
			t.Fatalf("public projection changed: %+v", own)
		}
		page := commonRequest.PageInfo{Page: 1, PageSize: 1}
		rows, total, err := Smart.DraftPage(7, "", &page)
		if err != nil || total != 2 || !slices.Equal(ids(rows), []uint{11}) {
			t.Fatalf("page leaked scope: %v, %d, %v", ids(rows), total, err)
		}
		if scalar(`SELECT jsonb_agg(to_jsonb(d) ORDER BY id)::text FROM smart_drafts d`) != before {
			t.Fatal("read changed stored drafts")
		}
	})
	t.Run("type status ordering limit and pagination boundaries", func(t *testing.T) {
		fixture(t, true)
		seed()
		exec(`INSERT INTO smart_drafts(id,created_at,updated_at,user_id,draft_type,status,payload,tenant_id)
    SELECT n,'2025-02-01'::timestamptz + (n-100)*interval '1 second','2025-02-01',7,'schedule',CASE WHEN n%2=0 THEN 'draft' ELSE 'processing' END,'{}',20 FROM generate_series(100,204) n;
    UPDATE smart_drafts SET created_at='2025-03-01' WHERE id IN(203,204)`)
		for _, filter := range []string{"schedule", "operation", "unknown"} {
			rows, err := Smart.Drafts(7, filter)
			expected := 100
			if filter == "operation" {
				expected = 1
			}
			if filter == "unknown" {
				expected = 0
			}
			if err != nil || len(rows) != expected {
				t.Fatalf("filter %q: %v %v", filter, ids(rows), err)
			}
			for _, row := range rows {
				if row.DraftType != filter {
					t.Fatalf("filter mismatch: %+v", row)
				}
			}
		}
		page := commonRequest.PageInfo{Page: 1, PageSize: 2}
		rows, total, err := Smart.DraftPage(7, "schedule", &page)
		if err != nil || total != 106 || !slices.Equal(ids(rows), []uint{204, 203}) {
			t.Fatalf("ties/order: %v %d %v", ids(rows), total, err)
		}
		page = commonRequest.PageInfo{Page: 2, PageSize: 100}
		rows, total, err = Smart.DraftPage(7, "schedule", &page)
		if err != nil || total != 106 || !slices.Equal(ids(rows), []uint{104, 103, 102, 101, 100, 10}) {
			t.Fatalf("page 2: %v %d %v", ids(rows), total, err)
		}
		for _, p := range []commonRequest.PageInfo{{Page: 0, PageSize: 0}, {Page: -5, PageSize: -8}, {Page: 1, PageSize: 1000}, {Page: math.MaxInt, PageSize: 100}} {
			page = p
			rows, total, err = Smart.DraftPage(7, "schedule", &page)
			expected := 10
			if p.PageSize == 1000 {
				expected = 100
			}
			if p.Page == math.MaxInt {
				expected = 0
			}
			if err != nil || total != 106 || len(rows) != expected {
				t.Fatalf("boundary %+v: %v %d %v", p, ids(rows), total, err)
			}
		}
	})
	for _, tc := range []struct {
		name, mutation string
		user           uint
	}{
		{"zero actor", "", 0}, {"overflow actor", "", uint(math.MaxUint64)}, {"unknown actor", "", 999},
		{"disabled actor", `UPDATE sys_users SET enable=2 WHERE id=7`, 7},
		{"deleted actor", `UPDATE sys_users SET deleted_at=now() WHERE id=7`, 7},
		{"disabled tenant", `UPDATE sys_tenants SET status='disabled' WHERE id=20`, 7},
		{"disabled department", `UPDATE sys_departments SET status='disabled' WHERE id=200`, 7},
		{"missing primary membership", `DELETE FROM sys_user_departments WHERE user_id=7`, 7},
		{"nonprimary membership", `UPDATE sys_user_departments SET is_primary=false WHERE user_id=7`, 7},
		{"null actor organization", `SET session_replication_role=replica; UPDATE sys_users SET tenant_id=NULL,primary_department_id=NULL WHERE id=7; SET session_replication_role=origin`, 7},
		{"wrong membership tenant", `SET session_replication_role=replica; UPDATE sys_user_departments SET tenant_id=1 WHERE user_id=7; SET session_replication_role=origin`, 7},
		{"replica session", `SET session_replication_role=replica`, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t, true)
			seed()
			if tc.mutation != "" {
				exec(tc.mutation)
			}
			defer exec(`SET session_replication_role=origin`)
			requireError(t, tc.user)
		})
	}
	for _, tc := range []struct{ name, mutation string }{
		{"missing draft table", `DROP TABLE smart_drafts`},
		{"missing organization table", `DROP TABLE sys_user_departments`},
		{"missing draft tenant column", `ALTER TABLE smart_drafts DROP COLUMN tenant_id CASCADE`},
		{"missing tenant index", `DROP INDEX idx_smart_drafts_tenant_user_id`},
		{"partial tenant index", `DROP INDEX idx_smart_drafts_tenant_user_id; CREATE INDEX idx_smart_drafts_tenant_user_id ON smart_drafts(tenant_id,user_id,id) WHERE tenant_id IS NOT NULL`},
		{"missing owner foreign key", `ALTER TABLE smart_drafts DROP CONSTRAINT fk_smart_drafts_tenant_user`},
		{"unvalidated owner foreign key", `ALTER TABLE smart_drafts DROP CONSTRAINT fk_smart_drafts_tenant_user; ALTER TABLE smart_drafts ADD CONSTRAINT fk_smart_drafts_tenant_user FOREIGN KEY(tenant_id,user_id) REFERENCES sys_users(tenant_id,id) ON DELETE RESTRICT NOT VALID`},
		{"missing draft primary key", `ALTER TABLE smart_drafts DROP CONSTRAINT smart_drafts_pkey`},
		{"ambiguous primary memberships", `DROP INDEX uq_sys_user_departments_primary; INSERT INTO sys_departments(id,tenant_id,parent_id,code,name,path) VALUES(201,20,200,'child','reader child','/200/'); INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(20,7,201,true)`},
		{"unknown draft hook", `CREATE FUNCTION reader_hook() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$; CREATE TRIGGER reader_hook BEFORE UPDATE ON smart_drafts FOR EACH ROW EXECUTE FUNCTION reader_hook()`},
	} {
		t.Run(tc.name, func(t *testing.T) { fixture(t, true); seed(); exec(tc.mutation); requireError(t, 7) })
	}
	t.Run("unexpanded default off schema stays readable without migration", func(t *testing.T) {
		fixture(t, false)
		exec(`INSERT INTO smart_drafts(id,created_at,user_id,draft_type,status,payload) VALUES(31,now(),7,'schedule','draft','{}')`)
		for _, flag := range []string{"", "false", "invalid"} {
			t.Setenv(smartDraftTenantReadEnv, flag)
			rows, err := Smart.Drafts(7, "")
			page := commonRequest.PageInfo{Page: 1, PageSize: 10}
			paged, total, pageErr := Smart.DraftPage(7, "", &page)
			if err != nil || pageErr != nil || total != 1 || !slices.Equal(ids(rows), []uint{31}) || !slices.Equal(ids(paged), []uint{31}) {
				t.Fatalf("legacy flag %q: %v %v %d %v", flag, err, pageErr, total, ids(rows))
			}
		}
		t.Setenv(smartDraftTenantReadEnv, "true")
		requireError(t, 7)
		if scalar(`SELECT count(*)::text FROM information_schema.columns WHERE table_schema='scope_smart_draft_read' AND table_name='smart_drafts' AND column_name='tenant_id'`) != "0" {
			t.Fatal("reader migrated legacy schema")
		}
	})
	t.Run("extra nonownership expressions retain expanded read compatibility", func(t *testing.T) {
		fixture(t, true)
		seed()
		exec(`ALTER TABLE smart_drafts ADD COLUMN read_copy bigint GENERATED ALWAYS AS (source_id+1) STORED, ADD CHECK(source_id>=0); CREATE INDEX read_expression ON smart_drafts ((length(last_error)))`)
		rows, err := Smart.Drafts(7, "")
		if err != nil || !slices.Equal(ids(rows), []uint{11, 10}) {
			t.Fatalf("reader applied writer purity restrictions: %v %v", ids(rows), err)
		}
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		paged, total, err := Smart.DraftPage(7, "", &page)
		if err != nil || total != 2 || !slices.Equal(ids(paged), []uint{11, 10}) {
			t.Fatalf("paged reader applied writer purity restrictions: %v %d %v", ids(paged), total, err)
		}
	})
	t.Run("fresh transaction rejects inherited read write and repeatable read read only", func(t *testing.T) {
		fixture(t, true)
		seed()
		for _, prepared := range []bool{false, true} {
			base := orm.Session(&gorm.Session{PrepareStmt: prepared})
			for _, opt := range []*sql.TxOptions{nil, {Isolation: sql.LevelRepeatableRead, ReadOnly: true}} {
				inherited := base.Begin(opt)
				if inherited.Error != nil {
					t.Fatal(inherited.Error)
				}
				global.MAA_DB = inherited
				requireError(t, 7)
				global.MAA_DB = orm
				inherited.Rollback()
			}
		}
	})
	t.Run("single schema binding ignores temp tenant shadow", func(t *testing.T) {
		fixture(t, true)
		seed()
		exec(`CREATE TEMP TABLE sys_tenants AS SELECT * FROM scope_smart_draft_read.sys_tenants; UPDATE scope_smart_draft_read.sys_tenants SET status='disabled' WHERE id=20`)
		defer exec(`DROP TABLE pg_temp.sys_tenants`)
		if scalar(`SELECT status FROM sys_tenants WHERE id=20`) != "active" {
			t.Fatal("temp shadow fixture not established")
		}
		requireError(t, 7)
		if scalar(`SELECT current_schema()`) != "scope_smart_draft_read" {
			t.Fatal("local schema binding leaked")
		}
	})
	t.Run("missing local membership has no later temp fallback", func(t *testing.T) {
		fixture(t, true)
		seed()
		exec(`CREATE TEMP TABLE sys_user_departments AS SELECT * FROM scope_smart_draft_read.sys_user_departments; ALTER TABLE scope_smart_draft_read.sys_user_departments RENAME TO hidden_members`)
		defer exec(`DROP TABLE pg_temp.sys_user_departments`)
		requireError(t, 7)
	})
	t.Run("empty and system search path reject", func(t *testing.T) {
		fixture(t, true)
		seed()
		defer exec(`SET search_path=scope_smart_draft_read`)
		for _, path := range []string{"''", "pg_catalog", "information_schema"} {
			exec(`SET search_path=` + path)
			requireError(t, 7)
		}
	})
	t.Run("cached connections survive online nullable tenant expansion", func(t *testing.T) {
		fixture(t, false)
		t.Setenv(smartDraftTenantReadEnv, "false")
		exec(`INSERT INTO smart_drafts(id,created_at,user_id,draft_type,status,payload) VALUES(32,now(),7,'schedule','draft','{}')`)
		prepared := orm.Session(&gorm.Session{PrepareStmt: true})
		global.MAA_DB = prepared
		defer func() { global.MAA_DB = orm }()
		rows, err := Smart.Drafts(7, "")
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		_, _, pageErr := Smart.DraftPage(7, "", &page)
		if err != nil || pageErr != nil || !slices.Equal(ids(rows), []uint{32}) {
			t.Fatalf("pre-expansion cache: %v %v", err, pageErr)
		}
		if _, err := datascope.Bootstrap(ctx, pool, cfg.Database); err != nil {
			t.Fatal(err)
		}
		if _, err := datascope.ExpandSmartDraft(ctx, pool, cfg.Database, schema); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO smart_drafts(id,created_at,user_id,draft_type,status,payload,tenant_id) VALUES(33,now(),7,'schedule','draft','{}',1)`)
		rows, err = Smart.Drafts(7, "")
		if err != nil || len(rows) != 2 {
			t.Fatalf("cached legacy projection changed after ADD COLUMN: %v %v", ids(rows), err)
		}
		t.Setenv(smartDraftTenantReadEnv, "true")
		rows, err = Smart.Drafts(7, "")
		page = commonRequest.PageInfo{Page: 1, PageSize: 10}
		paged, total, pageErr := Smart.DraftPage(7, "", &page)
		if err != nil || pageErr != nil || total != 1 || !slices.Equal(ids(rows), []uint{33}) || !slices.Equal(ids(paged), []uint{33}) {
			t.Fatalf("cached pilot projection: %v %v %d %v %v", ids(rows), ids(paged), total, err, pageErr)
		}
	})
	t.Run("select only reader needs no write or role table privilege", func(t *testing.T) {
		fixture(t, true)
		seed()
		exec(`CREATE ROLE r29_draft_reader; GRANT USAGE ON SCHEMA scope_smart_draft_read TO r29_draft_reader; GRANT SELECT ON sys_tenants,sys_departments,sys_user_departments,sys_users,smart_drafts TO r29_draft_reader; SET ROLE r29_draft_reader`)
		defer exec(`RESET ROLE`)
		if scalar(`SELECT has_table_privilege(current_user,'smart_drafts','UPDATE')::text`) != "false" || scalar(`SELECT has_table_privilege(current_user,'sys_authorities','SELECT')::text`) != "false" {
			t.Fatal("fixture reader overprivileged")
		}
		rows, err := Smart.Drafts(7, "")
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		paged, total, pageErr := Smart.DraftPage(7, "", &page)
		if err != nil || pageErr != nil || total != 2 || !slices.Equal(ids(rows), []uint{11, 10}) || !slices.Equal(ids(paged), []uint{11, 10}) {
			t.Fatalf("SELECT-only failure: %v %v %v %d %v", ids(rows), err, pageErr, total, ids(paged))
		}
	})
	for _, relation := range []string{"smart_drafts", "sys_users", "sys_user_departments", "sys_tenants"} {
		t.Run("RLS on "+relation+" fails closed", func(t *testing.T) {
			fixture(t, true)
			seed()
			exec(`GRANT USAGE ON SCHEMA scope_smart_draft_read TO r29_draft_reader; GRANT SELECT ON ALL TABLES IN SCHEMA scope_smart_draft_read TO r29_draft_reader; ALTER TABLE ` + relation + ` ENABLE ROW LEVEL SECURITY; CREATE POLICY reader_hide ON ` + relation + ` USING(false); SET ROLE r29_draft_reader`)
			defer exec(`RESET ROLE`)
			requireError(t, 7)
		})
	}
	for _, tc := range []struct{ name, revoke string }{
		{"tenant select denied", `REVOKE SELECT ON sys_tenants FROM r29_draft_reader`},
		{"count denied", `REVOKE SELECT ON smart_drafts FROM r29_draft_reader`},
		{"list denied after successful count", `REVOKE SELECT ON smart_drafts FROM r29_draft_reader; GRANT SELECT(id,user_id,tenant_id,draft_type,deleted_at) ON smart_drafts TO r29_draft_reader`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t, true)
			seed()
			exec(`GRANT USAGE ON SCHEMA scope_smart_draft_read TO r29_draft_reader; GRANT SELECT ON ALL TABLES IN SCHEMA scope_smart_draft_read TO r29_draft_reader; ` + tc.revoke + `; SET ROLE r29_draft_reader`)
			defer exec(`RESET ROLE`)
			if tc.name == "list denied after successful count" && scalar(`SELECT count(*)::text FROM smart_drafts WHERE tenant_id=20 AND user_id=7 AND deleted_at IS NULL`) != "2" {
				t.Fatal("count must succeed before real projection permission failure")
			}
			requireError(t, 7)
		})
	}
	t.Run("single primary remains readable without writer uniqueness index", func(t *testing.T) {
		fixture(t, true)
		seed()
		exec(`DROP INDEX uq_sys_user_departments_primary`)
		rows, err := Smart.Drafts(7, "")
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		paged, total, pageErr := Smart.DraftPage(7, "", &page)
		if err != nil || pageErr != nil || total != 2 || !slices.Equal(ids(rows), []uint{11, 10}) || !slices.Equal(ids(paged), []uint{11, 10}) {
			t.Fatalf("existing expansion contract changed: %v %v %v %d %v", ids(rows), err, pageErr, total, ids(paged))
		}
	})
	t.Run("partition descendants are read and held with access share locks", func(t *testing.T) {
		partitionedDrafts = true
		defer func() { partitionedDrafts = false }()
		fixture(t, true)
		seed()
		observed := 0
		var lockErr error
		const hook = "r29_draft_partition_locks"
		if err := orm.Callback().Query().After("gorm:query").Register(hook, func(query *gorm.DB) {
			if query.Statement.Table != "smart_drafts" {
				return
			}
			var locks int
			lockErr = query.Statement.ConnPool.QueryRowContext(ctx, `SELECT count(DISTINCT relation) FROM pg_locks WHERE pid=pg_backend_pid() AND mode='AccessShareLock' AND relation IN('smart_drafts_low'::regclass,'smart_drafts_high'::regclass)`).Scan(&locks)
			if lockErr == nil && locks != 2 {
				lockErr = fmt.Errorf("missing partition locks: %d", locks)
			}
			observed++
		}); err != nil {
			t.Fatal(err)
		}
		defer orm.Callback().Query().Remove(hook)
		rows, err := Smart.Drafts(7, "")
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		paged, total, pageErr := Smart.DraftPage(7, "", &page)
		if observed != 3 || lockErr != nil || err != nil || pageErr != nil || total != 2 || !slices.Equal(ids(rows), []uint{11, 10}) || !slices.Equal(ids(paged), []uint{11, 10}) {
			t.Fatalf("partition read: observations=%d locks=%v rows=%v page=%v total=%d errors=%v %v", observed, lockErr, ids(rows), ids(paged), total, err, pageErr)
		}
	})
	t.Run("real transaction end makes commit fail without partial rows", func(t *testing.T) {
		fixture(t, true)
		seed()
		ended := 0
		var rollbackErr error
		const hook = "r29_draft_commit_failure"
		if err := orm.Callback().Query().After("gorm:query").Register(hook, func(query *gorm.DB) {
			if query.Statement.Table != "smart_drafts" || strings.Contains(strings.ToLower(query.Statement.SQL.String()), "count(") {
				return
			}
			rollback, ok := query.Statement.ConnPool.(interface{ Rollback() error })
			if !ok {
				rollbackErr = fmt.Errorf("query did not use a real transaction: %T", query.Statement.ConnPool)
				return
			}
			rollbackErr = rollback.Rollback()
			ended++
		}); err != nil {
			t.Fatal(err)
		}
		defer orm.Callback().Query().Remove(hook)
		requireError(t, 7)
		if ended != 2 || rollbackErr != nil {
			t.Fatalf("real rollback instrumentation: %d %v", ended, rollbackErr)
		}
	})
	t.Run("count list share RR RO snapshot and next request sees revocation", func(t *testing.T) {
		fixture(t, true)
		seed()
		counted := make(chan struct{})
		written := make(chan error, 1)
		observed := false
		var modeErr error
		writer := stdlib.OpenDB(*cfg)
		writer.SetMaxOpenConns(1)
		defer writer.Close()
		go func() {
			select {
			case <-counted:
			case <-ctx.Done():
				written <- ctx.Err()
				return
			}
			_, err := writer.ExecContext(ctx, `BEGIN; UPDATE smart_drafts SET deleted_at=now() WHERE id=10; INSERT INTO smart_drafts(id,created_at,user_id,draft_type,status,payload,tenant_id) VALUES(16,'2025-04-01',7,'schedule','draft','{}',20); UPDATE sys_users SET enable=2 WHERE id=7; COMMIT`)
			written <- err
		}()
		const hook = "r29_draft_snapshot_barrier"
		if err := orm.Callback().Query().After("gorm:query").Register(hook, func(query *gorm.DB) {
			if observed || query.Statement.Table != "smart_drafts" || !strings.Contains(strings.ToLower(query.Statement.SQL.String()), "count(") {
				return
			}
			observed = true
			var isolation, readOnly, origin string
			var locks int
			modeErr = query.Statement.ConnPool.QueryRowContext(ctx, `SELECT current_setting('transaction_isolation'),current_setting('transaction_read_only'),current_setting('session_replication_role'),(SELECT count(DISTINCT relation) FROM pg_locks WHERE pid=pg_backend_pid() AND mode='AccessShareLock' AND relation IN('sys_tenants'::regclass,'sys_departments'::regclass,'sys_user_departments'::regclass,'sys_users'::regclass,'smart_drafts'::regclass))`).Scan(&isolation, &readOnly, &origin, &locks)
			if modeErr == nil && (isolation != "repeatable read" || readOnly != "on" || origin != "origin" || locks != 5) {
				modeErr = fmt.Errorf("wrong snapshot/locks: %s %s %s %d", isolation, readOnly, origin, locks)
			}
			close(counted)
			if err := <-written; err != nil {
				modeErr = err
			}
		}); err != nil {
			t.Fatal(err)
		}
		defer orm.Callback().Query().Remove(hook)
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		rows, total, err := Smart.DraftPage(7, "", &page)
		if !observed || modeErr != nil || err != nil || total != 2 || !slices.Equal(ids(rows), []uint{11, 10}) {
			t.Fatalf("count/list snapshot: observed=%v mode=%v rows=%v total=%d err=%v", observed, modeErr, ids(rows), total, err)
		}
		if scalar(`SELECT enable::text FROM sys_users WHERE id=7`) != "2" || scalar(`SELECT count(*)::text FROM smart_drafts WHERE id=16`) != "1" {
			t.Fatal("concurrent revoke/data mutation did not commit")
		}
		requireError(t, 7)
	})
}
