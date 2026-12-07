package service

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	scheduleModel "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	scheduleService "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/service"
	smartModel "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"github.com/WangMi2022/mit-assets-admin/server/utils"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSmartDraftTenantWritePostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with disposable PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	const schema = "scope_smart_draft_write"
	const authority = 870031
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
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
	previous := global.MAA_DB
	global.MAA_DB = orm
	defer func() { global.MAA_DB = previous }()
	for _, flag := range []string{"MAA_SCHEDULE_TENANT_DUAL_WRITE", "MAA_SCHEDULE_TENANT_INBOX", "MAA_SCHEDULE_TENANT_CALENDAR_EDIT"} {
		t.Setenv(flag, "")
	}
	t.Setenv("MAA_SMART_DRAFT_TENANT_WRITE", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "true")
	t.Setenv("MAA_SMART_DRAFT_TENANT_READ", "true")
	fixture := func(t *testing.T) {
		t.Helper()
		activeT = t
		exec(`DROP SCHEMA IF EXISTS scope_smart_draft_write CASCADE; CREATE SCHEMA scope_smart_draft_write;
		 CREATE TABLE sys_users(id bigint PRIMARY KEY,deleted_at timestamptz,enable integer NOT NULL,authority_id bigint);
		 CREATE TABLE sys_authorities(authority_id bigint PRIMARY KEY,deleted_at timestamptz);
		 INSERT INTO sys_users VALUES(1,NULL,1,888),(7,NULL,1,888),(8,NULL,1,888);
		 INSERT INTO sys_authorities VALUES(888,NULL)`)
		if err := orm.AutoMigrate(&scheduleModel.WorkSchedule{}, &scheduleModel.WorkScheduleNotification{}, &smartModel.SmartDraft{}); err != nil {
			t.Fatal(err)
		}
		if _, err := datascope.Bootstrap(ctx, pool, cfg.Database); err != nil {
			t.Fatal(err)
		}
		if _, err := datascope.ExpandSchedule(ctx, pool, cfg.Database); err != nil {
			t.Fatal(err)
		}
		if _, err := datascope.ExpandSmartDraft(ctx, pool, cfg.Database, schema); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO sys_tenants(id,code,name) VALUES(20,'draft','fixture');
		 INSERT INTO sys_departments(id,tenant_id,code,name,path) VALUES(200,20,'root','fixture','/');
		 DELETE FROM sys_user_departments WHERE user_id IN(7,8);
		 UPDATE sys_users SET tenant_id=20,primary_department_id=200 WHERE id IN(7,8);
		 INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(20,7,200,true),(20,8,200,true);
		 UPDATE sys_authorities SET data_scope='all' WHERE authority_id=888;
		 INSERT INTO smart_drafts(id,user_id,tenant_id,draft_type,status,payload,last_error)
		 VALUES(10,7,20,'schedule','draft','{"clientKey":"r31-key","title":"private draft","date":"2030-01-03","time":"09:15","location":"west","note":"source","todos":["check"]}','prior diagnostic')`)
	}
	fixture(t)
	enforcer := utils.GetCasbin()
	if enforcer == nil {
		t.Fatal("Casbin unavailable")
	}
	enforcer.EnableAutoSave(false)
	for _, role := range []int{authority, 888} {
		subject := strconv.Itoa(role)
		added, err := enforcer.AddPolicy(subject, "/workSchedule/create", "POST")
		if err != nil || !added {
			t.Fatalf("fixture permission: %v %v", added, err)
		}
	}
	defer func() {
		for _, role := range []int{authority, 888} {
			if _, err := enforcer.RemovePolicy(strconv.Itoa(role), "/workSchedule/create", "POST"); err != nil {
				t.Error(err)
			}
		}
		_ = enforcer.InvalidateCache()
		enforcer.EnableAutoSave(true)
	}()
	snapshot := func() string {
		return scalar(`SELECT jsonb_build_array((SELECT coalesce(jsonb_agg(to_jsonb(d) ORDER BY id),'[]') FROM smart_drafts d),(SELECT coalesce(jsonb_agg(to_jsonb(s) ORDER BY id),'[]') FROM work_schedules s))::text`)
	}
	requireRejected := func(t *testing.T, user, role uint) error {
		t.Helper()
		before := snapshot()
		result, err := Smart.AcceptDraft(ctx, user, role, "fixture", 10)
		if err == nil || result != nil {
			t.Fatalf("rejected accept returned data: %+v, %v", result, err)
		}
		if after := snapshot(); after != before {
			t.Fatalf("failed accept changed persisted draft or target: before %s, after %s", before, after)
		}
		return err
	}
	t.Run("assigned schedule draft creates visible tenant target with dual write disabled", func(t *testing.T) {
		fixture(t)
		result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
		created, ok := result.(scheduleResponse.WorkSchedule)
		if err != nil || !ok || created.ID == 0 {
			t.Fatalf("strict accept: %+v, %v", result, err)
		}
		rows, err := scheduleService.WorkSchedule.List(ctx, 7)
		if err != nil || len(rows) != 1 || rows[0].ID != created.ID {
			t.Fatalf("strict target not visible in tenant calendar: %+v, %v", rows, err)
		}
		drafts, err := Smart.Drafts(7, "")
		if err != nil || len(drafts) != 1 || drafts[0].Status != smartModel.DraftStatusAccepted || drafts[0].LastError != "" {
			t.Fatalf("strict draft completion: %+v, %v", drafts, err)
		}
	})
	for _, tc := range []struct{ name, mutation, code string }{
		{"final accepted update rolls back new target", `ALTER TABLE smart_drafts ADD CONSTRAINT r31_final_failure CHECK(status <> 'accepted')`, "23514"},
		{"commit only deferred failure rolls back both", `CREATE TABLE r31_states(value varchar(24) PRIMARY KEY); INSERT INTO r31_states VALUES('draft'),('processing'); ALTER TABLE smart_drafts ADD CONSTRAINT r31_commit_failure FOREIGN KEY(status) REFERENCES r31_states(value) DEFERRABLE INITIALLY DEFERRED`, "23503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t)
			exec(tc.mutation)
			err := requireRejected(t, 7, authority)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != tc.code {
				t.Fatalf("expected finalization SQLSTATE %s: %v", tc.code, err)
			}
			if strings.Contains(err.Error(), "SQLSTATE") || strings.Contains(err.Error(), "r31_") || strings.Contains(err.Error(), "smart_drafts") {
				t.Fatalf("public confirmation disclosed database internals: %s", err.Error())
			}
		})
	}
	for _, tc := range []struct {
		name, mutation string
		user           uint
	}{
		{"zero actor", "", 0}, {"overflow actor", "", uint(math.MaxUint64)}, {"unknown actor", "", 999},
		{"disabled actor", `UPDATE sys_users SET enable=2 WHERE id=7`, 7},
		{"deleted actor", `UPDATE sys_users SET deleted_at=now() WHERE id=7`, 7},
		{"inactive tenant", `UPDATE sys_tenants SET status='disabled' WHERE id=20`, 7},
		{"inactive primary department", `UPDATE sys_departments SET status='disabled' WHERE id=200`, 7},
		{"missing primary membership", `DELETE FROM sys_user_departments WHERE user_id=7`, 7},
		{"nonprimary membership", `UPDATE sys_user_departments SET is_primary=false WHERE user_id=7`, 7},
		{"null actor assignment", `SET session_replication_role=replica; UPDATE sys_users SET tenant_id=NULL,primary_department_id=NULL WHERE id=7; SET session_replication_role=origin`, 7},
		{"null draft assignment", `UPDATE smart_drafts SET tenant_id=NULL WHERE id=10`, 7},
		{"wrong tenant draft", `SET session_replication_role=replica; UPDATE smart_drafts SET tenant_id=1 WHERE id=10; SET session_replication_role=origin`, 7},
		{"another user same tenant", `UPDATE smart_drafts SET user_id=8 WHERE id=10`, 7},
		{"soft deleted draft", `UPDATE smart_drafts SET deleted_at=now() WHERE id=10`, 7},
		{"expired draft", `UPDATE smart_drafts SET expires_at=now()-interval '1 second' WHERE id=10`, 7},
		{"processing draft", `UPDATE smart_drafts SET status='processing' WHERE id=10`, 7},
		{"accepted retry", `UPDATE smart_drafts SET status='accepted' WHERE id=10`, 7},
		{"operation accept dependency", `UPDATE smart_drafts SET draft_type='operation' WHERE id=10`, 7},
		{"unknown draft type", `UPDATE smart_drafts SET draft_type='other' WHERE id=10`, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t)
			if tc.mutation != "" {
				exec(tc.mutation)
			}
			requireRejected(t, tc.user, authority)
		})
	}
	t.Run("role 888 and all scope remain self", func(t *testing.T) {
		fixture(t)
		exec(`UPDATE smart_drafts SET user_id=8 WHERE id=10`)
		if err := requireRejected(t, 7, 888); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatal(err)
		}
	})
	t.Run("missing API permission", func(t *testing.T) { fixture(t); requireRejected(t, 7, 870032) })
	for _, tc := range []struct{ name, value string }{
		{"wrong typed key", `{"clientKey":42}`}, {"blank key", `{"clientKey":"   "}`},
		{"wrong typed title", `{"title":42}`}, {"blank title", `{"title":" "}`},
		{"wrong typed date", `{"date":2030}`}, {"invalid date", `{"date":"2030-02-30"}`},
		{"wrong typed time", `{"time":false}`}, {"invalid time", `{"time":"25:01"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t)
			exec(`UPDATE smart_drafts SET payload=payload || $1::jsonb WHERE id=10`, tc.value)
			requireRejected(t, 7, authority)
		})
	}
	seedTarget := func() {
		exec(`INSERT INTO work_schedules(id,user_id,client_key,title,schedule_date,schedule_time,type,tenant_id) VALUES(50,7,'r31-key','existing target','2030-01-03','09:15','meeting',20)`)
	}
	t.Run("reuse owned target preserves saved fields", func(t *testing.T) {
		fixture(t)
		seedTarget()
		result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
		reused, ok := result.(scheduleResponse.WorkSchedule)
		if err != nil || !ok || reused.ID != 50 || reused.Title != "existing target" || reused.Type != "meeting" {
			t.Fatalf("reuse: %+v %v", result, err)
		}
		if scalar(`SELECT count(*)::text FROM work_schedules`) != "1" {
			t.Fatal("duplicate target")
		}
	})
	for _, tc := range []struct{ name, mutation string }{
		{"reuse validates payload first", `UPDATE smart_drafts SET payload=payload || '{"date":"invalid"}'::jsonb WHERE id=10`},
		{"NULL target key is reserved", `UPDATE work_schedules SET tenant_id=NULL WHERE id=50`},
		{"wrong tenant target key is reserved", `SET session_replication_role=replica; UPDATE work_schedules SET tenant_id=1 WHERE id=50; SET session_replication_role=origin`},
		{"deleted target key is reserved", `UPDATE work_schedules SET deleted_at=now() WHERE id=50`},
		{"reuse finalization failure preserves target", `ALTER TABLE smart_drafts ADD CHECK(status <> 'accepted')`},
	} {
		t.Run(tc.name, func(t *testing.T) { fixture(t); seedTarget(); exec(tc.mutation); requireRejected(t, 7, authority) })
	}
	t.Run("same key belonging to another user is never reused", func(t *testing.T) {
		fixture(t)
		seedTarget()
		exec(`UPDATE work_schedules SET user_id=8 WHERE id=50`)
		result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
		created, ok := result.(scheduleResponse.WorkSchedule)
		if err != nil || !ok || created.ID == 50 {
			t.Fatalf("peer key: %+v %v", result, err)
		}
		rows, err := scheduleService.WorkSchedule.List(ctx, 8)
		if err != nil || len(rows) != 1 || rows[0].Title != "existing target" {
			t.Fatalf("peer changed: %+v %v", rows, err)
		}
	})
	for _, tc := range []struct{ name, mutation string }{
		{"missing organization table", `DROP TABLE sys_user_departments`},
		{"missing draft ownership column", `ALTER TABLE smart_drafts DROP COLUMN tenant_id CASCADE`},
		{"missing draft owner FK", `ALTER TABLE smart_drafts DROP CONSTRAINT fk_smart_drafts_tenant_user`},
		{"draft FK not validated", `ALTER TABLE smart_drafts DROP CONSTRAINT fk_smart_drafts_tenant_user; ALTER TABLE smart_drafts ADD CONSTRAINT fk_smart_drafts_tenant_user FOREIGN KEY(tenant_id,user_id) REFERENCES sys_users(tenant_id,id) ON DELETE RESTRICT NOT VALID`},
		{"draft RI disabled", `ALTER TABLE smart_drafts DISABLE TRIGGER ALL`},
		{"missing draft lookup index", `DROP INDEX idx_smart_drafts_tenant_user_id`},
		{"partial draft lookup index", `DROP INDEX idx_smart_drafts_tenant_user_id; CREATE INDEX idx_smart_drafts_tenant_user_id ON smart_drafts(tenant_id,user_id,id) WHERE tenant_id IS NOT NULL`},
		{"draft hook rejected", `CREATE FUNCTION r31_hook() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$; CREATE TRIGGER r31_hook BEFORE UPDATE ON smart_drafts FOR EACH ROW EXECUTE FUNCTION r31_hook()`},
		{"missing schedule ownership column", `ALTER TABLE work_schedules DROP COLUMN tenant_id CASCADE`},
		{"missing reminder ownership column", `ALTER TABLE work_schedule_notifications DROP COLUMN tenant_id CASCADE`},
		{"missing schedule client uniqueness", `DROP INDEX idx_work_schedule_user_client`},
		{"partial schedule client uniqueness", `DROP INDEX idx_work_schedule_user_client; CREATE UNIQUE INDEX r31_partial ON work_schedules(user_id,client_key) WHERE deleted_at IS NULL`},
		{"wrong schedule unique key", `DROP INDEX idx_work_schedule_user_client; CREATE UNIQUE INDEX r31_wrong ON work_schedules(client_key,user_id)`},
		{"expression schedule unique key", `DROP INDEX idx_work_schedule_user_client; CREATE UNIQUE INDEX r31_expr ON work_schedules(user_id,lower(client_key))`},
		{"nondefault unique opclass", `DROP INDEX idx_work_schedule_user_client; CREATE UNIQUE INDEX r31_ops ON work_schedules(user_id,client_key varchar_pattern_ops)`},
		{"nondefault unique collation", `DROP INDEX idx_work_schedule_user_client; CREATE UNIQUE INDEX r31_collation ON work_schedules(user_id,client_key COLLATE "C")`},
		{"deferred schedule unique key", `DROP INDEX idx_work_schedule_user_client; ALTER TABLE work_schedules ADD CONSTRAINT r31_deferred UNIQUE(user_id,client_key) DEFERRABLE INITIALLY IMMEDIATE`},
		{"missing primary uniqueness", `DROP INDEX uq_sys_user_departments_primary`},
		{"wrong primary predicate", `DROP INDEX uq_sys_user_departments_primary; CREATE UNIQUE INDEX r31_primary ON sys_user_departments(user_id) WHERE NOT is_primary`},
		{"weaker primary predicate", `DROP INDEX uq_sys_user_departments_primary; CREATE UNIQUE INDEX r31_primary ON sys_user_departments(user_id) WHERE is_primary AND tenant_id=20`},
		{"duplicate primary rows", `DROP INDEX uq_sys_user_departments_primary; INSERT INTO sys_departments(id,tenant_id,parent_id,code,name,path) VALUES(201,20,200,'second','second','/200/'); INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(20,7,201,true)`},
	} {
		t.Run(tc.name, func(t *testing.T) { fixture(t); exec(tc.mutation); requireRejected(t, 7, authority) })
	}
	t.Run("read contract still tolerates missing primary unique index", func(t *testing.T) {
		fixture(t)
		exec(`DROP INDEX uq_sys_user_departments_primary`)
		rows, err := Smart.Drafts(7, "")
		if err != nil || len(rows) != 1 {
			t.Fatalf("old reader tightened: %+v %v", rows, err)
		}
		requireRejected(t, 7, authority)
	})
	t.Run("independent false flags do not disable strict confirmation", func(t *testing.T) {
		fixture(t)
		for _, flag := range []string{"MAA_SCHEDULE_TENANT_DUAL_WRITE", "MAA_SCHEDULE_TENANT_INBOX", "MAA_SCHEDULE_TENANT_CALENDAR_EDIT", "MAA_SCHEDULE_TENANT_CALENDAR_READ", "MAA_SMART_DRAFT_TENANT_READ"} {
			t.Setenv(flag, "false")
		}
		t.Setenv(smartDraftTenantWriteEnv, " TrUe ")
		result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
		if err != nil || result == nil || scalar(`SELECT tenant_id::text FROM work_schedules`) != "20" {
			t.Fatalf("independent strict flag: %+v %v", result, err)
		}
	})
	t.Run("missing business tables fail without migration", func(t *testing.T) {
		fixture(t)
		exec(`DROP TABLE smart_drafts`)
		result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
		if err == nil || result != nil || scalar(`SELECT count(*)::text FROM work_schedules`) != "0" {
			t.Fatalf("missing draft gate: %+v %v", result, err)
		}
	})
	t.Run("fresh transactions override inherited session defaults", func(t *testing.T) {
		fixture(t)
		exec(`SET default_transaction_isolation='repeatable read'; SET default_transaction_read_only=on`)
		defer exec(`SET default_transaction_isolation='read committed'; SET default_transaction_read_only=off`)
		result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
		if err != nil || result == nil {
			t.Fatalf("explicit transaction options: %+v %v", result, err)
		}
	})
	t.Run("replica session rejects before writes", func(t *testing.T) {
		fixture(t)
		exec(`SET session_replication_role=replica`)
		defer exec(`SET session_replication_role=origin`)
		requireRejected(t, 7, authority)
	})
	t.Run("reject nested and prepared inherited transactions", func(t *testing.T) {
		fixture(t)
		for _, prepared := range []bool{false, true} {
			for _, opt := range []*sql.TxOptions{nil, {Isolation: sql.LevelRepeatableRead, ReadOnly: true}} {
				tx := orm.Session(&gorm.Session{PrepareStmt: prepared}).Begin(opt)
				if tx.Error != nil {
					t.Fatal(tx.Error)
				}
				global.MAA_DB = tx
				result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
				global.MAA_DB = orm
				tx.Rollback()
				if err == nil || result != nil {
					t.Fatalf("nested returned result: %+v %v", result, err)
				}
			}
		}
	})
	t.Run("prepared fresh connection works", func(t *testing.T) {
		fixture(t)
		global.MAA_DB = orm.Session(&gorm.Session{PrepareStmt: true})
		defer func() { global.MAA_DB = orm }()
		result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
		if err != nil || result == nil {
			t.Fatalf("prepared fresh: %+v %v", result, err)
		}
	})
	t.Run("empty and system schema reject", func(t *testing.T) {
		fixture(t)
		defer exec(`SET search_path=scope_smart_draft_write`)
		for _, path := range []string{"''", "pg_catalog", "information_schema"} {
			exec(`SET search_path=` + path)
			result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
			if err == nil || result != nil {
				t.Fatalf("invalid schema: %+v %v", result, err)
			}
		}
	})
	t.Run("temp shadow cannot replace disabled tenant", func(t *testing.T) {
		fixture(t)
		exec(`CREATE TEMP TABLE sys_tenants AS SELECT * FROM scope_smart_draft_write.sys_tenants; UPDATE scope_smart_draft_write.sys_tenants SET status='disabled' WHERE id=20`)
		defer exec(`DROP TABLE pg_temp.sys_tenants`)
		requireRejected(t, 7, authority)
		if scalar(`SELECT current_schema()`) != "scope_smart_draft_write" {
			t.Fatal("local path escaped transaction")
		}
	})
	t.Run("missing local membership never falls through temp", func(t *testing.T) {
		fixture(t)
		exec(`CREATE TEMP TABLE sys_user_departments AS SELECT * FROM scope_smart_draft_write.sys_user_departments; ALTER TABLE scope_smart_draft_write.sys_user_departments RENAME TO hidden_members`)
		defer exec(`DROP TABLE pg_temp.sys_user_departments`)
		requireRejected(t, 7, authority)
	})
	t.Run("transaction helper rejects zero and foreign scope and rolls back tentative insert", func(t *testing.T) {
		fixture(t)
		pool.SetMaxOpenConns(4)
		defer pool.SetMaxOpenConns(1)
		payload := scheduleRequest.WorkScheduleUpsert{ClientKey: "helper-key", Title: "tentative", Date: "2030-01-03", Time: "09:15", Type: "announcement"}
		tx := orm.Begin()
		defer tx.Rollback()
		if err := datascope.PrepareSmartDraftScheduleWrite(ctx, tx.Statement.ConnPool); err != nil {
			t.Fatal(err)
		}
		scope, err := datascope.ResolvePersonalWrite(ctx, tx, 7)
		if err != nil {
			t.Fatal(err)
		}
		other := orm.Begin()
		defer other.Rollback()
		for _, candidate := range []*gorm.DB{nil, orm, other} {
			if result, err := scheduleService.WorkSchedule.CreateOnceInTx(ctx, candidate, scope, payload); err == nil || result.ID != 0 {
				t.Fatalf("foreign transaction scope: %+v %v", result, err)
			}
		}
		if result, err := scheduleService.WorkSchedule.CreateOnceInTx(ctx, tx, datascope.PersonalScope{}, payload); err == nil || result.ID != 0 {
			t.Fatalf("zero scope: %+v %v", result, err)
		}
		result, err := scheduleService.WorkSchedule.CreateOnceInTx(ctx, tx.Session(&gorm.Session{PrepareStmt: true}), scope, payload)
		if err != nil || result.ID == 0 {
			t.Fatalf("prepared same transaction: %+v %v", result, err)
		}
		if scalar(`SELECT count(*)::text FROM work_schedules`) != "0" {
			t.Fatal("helper committed before caller")
		}
		tx.Rollback()
		if scalar(`SELECT count(*)::text FROM work_schedules`) != "0" {
			t.Fatal("helper escaped rollback")
		}
	})
	for _, relation := range []string{"smart_drafts", "work_schedules", "sys_users", "sys_tenants", "sys_departments", "sys_user_departments"} {
		t.Run("RLS fails closed on "+relation, func(t *testing.T) {
			fixture(t)
			before := snapshot()
			exec(`DO $$ BEGIN IF NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='r31_writer') THEN CREATE ROLE r31_writer; END IF; END $$;
			 GRANT USAGE ON SCHEMA scope_smart_draft_write TO r31_writer; GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA scope_smart_draft_write TO r31_writer; GRANT USAGE,SELECT ON ALL SEQUENCES IN SCHEMA scope_smart_draft_write TO r31_writer;
			 ALTER TABLE ` + relation + ` ENABLE ROW LEVEL SECURITY; CREATE POLICY r31_hide ON ` + relation + ` USING(false); SET ROLE r31_writer`)
			result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
			exec(`RESET ROLE`)
			if err == nil || result != nil || snapshot() != before {
				t.Fatalf("RLS leaked or mutated: %+v %v", result, err)
			}
		})
	}
	for _, tc := range []struct {
		name, body string
		success    bool
	}{
		{"persisted schedule projection", `NEW.title:='persisted title'; RETURN NEW;`, true},
		{"schedule hook removes ownership", `NEW.tenant_id:=NULL; RETURN NEW;`, false},
		{"schedule hook suppresses insertion", `RETURN NULL;`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t)
			exec(`CREATE FUNCTION r31_target_hook() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN ` + tc.body + ` END $$; CREATE TRIGGER r31_target_hook BEFORE INSERT ON work_schedules FOR EACH ROW EXECUTE FUNCTION r31_target_hook()`)
			if !tc.success {
				requireRejected(t, 7, authority)
				return
			}
			result, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", 10)
			created, ok := result.(scheduleResponse.WorkSchedule)
			if err != nil || !ok || created.Title != "persisted title" {
				t.Fatalf("persisted projection: %+v %v", result, err)
			}
		})
	}
	t.Run("cancelled confirmation leaves no partial result", func(t *testing.T) {
		fixture(t)
		before := snapshot()
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		result, err := Smart.AcceptDraft(stopped, 7, authority, "fixture", 10)
		if err == nil || result != nil || snapshot() != before {
			t.Fatalf("cancelled: %+v %v", result, err)
		}
	})

	// Every concurrent assertion observes a real backend waiting on a known
	// blocker. A bounded polling interval is only pacing, never the barrier.
	waitBlocked := func(t *testing.T, blocker, also int, pattern string, excluded ...int) int {
		t.Helper()
		excludedPID := 0
		if len(excluded) != 0 {
			excludedPID = excluded[0]
		}
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			var pid int
			err := pool.QueryRowContext(waitCtx, `SELECT a.pid FROM pg_catalog.pg_stat_activity a WHERE a.datname=current_database() AND a.pid<>pg_backend_pid() AND a.pid<>$4 AND a.state='active' AND a.query LIKE $3 AND ($1=ANY(pg_catalog.pg_blocking_pids(a.pid)) OR $2=ANY(pg_catalog.pg_blocking_pids(a.pid))) LIMIT 1`, blocker, also, pattern, excludedPID).Scan(&pid)
			if err == nil {
				return pid
			}
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("observe blocker %d/%d for %s: %v", blocker, also, pattern, err)
			}
			select {
			case <-waitCtx.Done():
				t.Fatalf("no real wait on %d/%d for %s", blocker, also, pattern)
			case <-tick.C:
			}
		}
	}
	type acceptOutcome struct {
		value any
		err   error
	}
	startAccept := func(t *testing.T, id uint) func() acceptOutcome {
		t.Helper()
		callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		done := make(chan struct{})
		var out acceptOutcome
		go func() {
			defer close(done)
			out.value, out.err = Smart.AcceptDraft(callCtx, 7, authority, "fixture", id)
		}()
		t.Cleanup(func() { cancel(); <-done })
		return func() acceptOutcome { <-done; return out }
	}
	startSQL := func(t *testing.T, tx *sql.Tx, statement string) func() error {
		t.Helper()
		callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		done := make(chan struct{})
		var err error
		go func() { defer close(done); _, err = tx.ExecContext(callCtx, statement) }()
		t.Cleanup(func() { cancel(); <-done })
		return func() error { <-done; return err }
	}
	blockerTx := func(t *testing.T) (*sql.Tx, int) {
		t.Helper()
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var pid int
		if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		return tx, pid
	}
	txExec := func(t *testing.T, tx *sql.Tx, statement string) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("concurrent confirmation of one draft has exactly one winner", func(t *testing.T) {
		fixture(t)
		pool.SetMaxOpenConns(6)
		defer pool.SetMaxOpenConns(1)
		block, pid := blockerTx(t)
		defer block.Rollback()
		txExec(t, block, `SELECT id FROM smart_drafts WHERE id=10 FOR UPDATE`)
		first := startAccept(t, 10)
		firstPID := waitBlocked(t, pid, 0, "%smart_drafts%FOR UPDATE%")
		second := startAccept(t, 10)
		waitBlocked(t, pid, firstPID, "%smart_drafts%FOR UPDATE%", firstPID)
		if err := block.Commit(); err != nil {
			t.Fatal(err)
		}
		a, b := first(), second()
		wins := 0
		for _, out := range []acceptOutcome{a, b} {
			if out.err == nil && out.value != nil {
				wins++
			} else if out.value != nil || !errors.Is(out.err, gorm.ErrRecordNotFound) {
				t.Fatalf("unexpected losing result: %+v", out)
			}
		}
		if wins != 1 || scalar(`SELECT count(*)::text FROM work_schedules`) != "1" || scalar(`SELECT status FROM smart_drafts WHERE id=10`) != "accepted" {
			t.Fatalf("duplicate processing: %+v %+v", a, b)
		}
	})
	for _, tc := range []struct {
		name, change string
		success      bool
	}{
		{"payload refreshed after lock wait", `UPDATE smart_drafts SET payload=payload || '{"title":"fresh locked title","clientKey":"fresh-key"}'::jsonb WHERE id=10`, true},
		{"expiry rechecked after lock wait", `UPDATE smart_drafts SET expires_at=now()-interval '1 second' WHERE id=10`, false},
		{"status rechecked after lock wait", `UPDATE smart_drafts SET status='accepted' WHERE id=10`, false},
		{"type rechecked after lock wait", `UPDATE smart_drafts SET draft_type='operation' WHERE id=10`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t)
			pool.SetMaxOpenConns(6)
			defer pool.SetMaxOpenConns(1)
			block, pid := blockerTx(t)
			defer block.Rollback()
			txExec(t, block, `SELECT id FROM smart_drafts WHERE id=10 FOR UPDATE`)
			finish := startAccept(t, 10)
			waitBlocked(t, pid, 0, "%smart_drafts%FOR UPDATE%")
			txExec(t, block, tc.change)
			if err := block.Commit(); err != nil {
				t.Fatal(err)
			}
			out := finish()
			if tc.success {
				created, ok := out.value.(scheduleResponse.WorkSchedule)
				if out.err != nil || !ok || created.Title != "fresh locked title" || scalar(`SELECT client_key FROM work_schedules`) != "fresh-key" {
					t.Fatalf("stale payload: %+v", out)
				}
			} else if out.err == nil || out.value != nil || scalar(`SELECT count(*)::text FROM work_schedules`) != "0" || scalar(`SELECT last_error FROM smart_drafts WHERE id=10`) != "prior diagnostic" {
				t.Fatalf("stale validation after wait: %+v", out)
			}
		})
	}
	t.Run("actor revocation before resolve is rechecked after wait", func(t *testing.T) {
		fixture(t)
		pool.SetMaxOpenConns(6)
		defer pool.SetMaxOpenConns(1)
		block, pid := blockerTx(t)
		defer block.Rollback()
		txExec(t, block, `UPDATE sys_users SET enable=2 WHERE id=7`)
		finish := startAccept(t, 10)
		waitBlocked(t, pid, 0, "%FOR SHARE OF u, t, d, m%")
		if err := block.Commit(); err != nil {
			t.Fatal(err)
		}
		out := finish()
		if out.err == nil || out.value != nil || scalar(`SELECT count(*)::text FROM work_schedules`) != "0" {
			t.Fatalf("revoked actor accepted: %+v", out)
		}
	})
	t.Run("actor ownership stays locked until confirmation commits", func(t *testing.T) {
		fixture(t)
		pool.SetMaxOpenConns(6)
		defer pool.SetMaxOpenConns(1)
		block, pid := blockerTx(t)
		defer block.Rollback()
		txExec(t, block, `SELECT id FROM smart_drafts WHERE id=10 FOR UPDATE`)
		finish := startAccept(t, 10)
		writerPID := waitBlocked(t, pid, 0, "%smart_drafts%FOR UPDATE%")
		revoker, _ := blockerTx(t)
		defer revoker.Rollback()
		revoked := startSQL(t, revoker, `UPDATE sys_users SET enable=2 WHERE id=7`)
		waitBlocked(t, writerPID, 0, "%UPDATE sys_users%")
		if err := block.Commit(); err != nil {
			t.Fatal(err)
		}
		out := finish()
		if out.err != nil || out.value == nil {
			t.Fatalf("in-flight owner protection: %+v", out)
		}
		if err := revoked(); err != nil {
			t.Fatal(err)
		}
		if err := revoker.Commit(); err != nil {
			t.Fatal(err)
		}
		if scalar(`SELECT tenant_id::text FROM work_schedules`) != "20" {
			t.Fatal("target ownership changed")
		}
	})
	t.Run("all relation gates precede actor locks and recheck DDL after wait", func(t *testing.T) {
		fixture(t)
		pool.SetMaxOpenConns(6)
		defer pool.SetMaxOpenConns(1)
		block, pid := blockerTx(t)
		defer block.Rollback()
		txExec(t, block, `LOCK TABLE work_schedules IN ACCESS EXCLUSIVE MODE`)
		finish := startAccept(t, 10)
		waitBlocked(t, pid, 0, "%LOCK TABLE sys_users, work_schedules%")
		txExec(t, block, `SET LOCAL lock_timeout='1s'; UPDATE sys_users SET enable=2 WHERE id=7; UPDATE sys_users SET enable=1 WHERE id=7; DROP INDEX idx_work_schedule_user_client`)
		if err := block.Commit(); err != nil {
			t.Fatal(err)
		}
		out := finish()
		if out.err == nil || out.value != nil || !errors.Is(out.err, datascope.ErrUnsafeSmartDraftExpansion) || scalar(`SELECT count(*)::text FROM work_schedules`) != "0" {
			t.Fatalf("gate reused prewait structure: %+v", out)
		}
	})
	t.Run("concurrent unique conflict aborts rather than retrying outside transaction", func(t *testing.T) {
		fixture(t)
		pool.SetMaxOpenConns(6)
		defer pool.SetMaxOpenConns(1)
		block, pid := blockerTx(t)
		defer block.Rollback()
		txExec(t, block, `INSERT INTO work_schedules(id,user_id,client_key,title,schedule_date,schedule_time,type,tenant_id) VALUES(50,7,'r31-key','concurrent winner','2030-01-03','09:15','meeting',20)`)
		finish := startAccept(t, 10)
		waitBlocked(t, pid, 0, "%INSERT INTO%work_schedules%")
		if err := block.Commit(); err != nil {
			t.Fatal(err)
		}
		out := finish()
		var pgErr *pgconn.PgError
		if out.err == nil || out.value != nil || !errors.As(out.err, &pgErr) || pgErr.Code != "23505" || scalar(`SELECT status || ':' || last_error FROM smart_drafts WHERE id=10`) != "draft:prior diagnostic" || scalar(`SELECT count(*)::text FROM work_schedules`) != "1" {
			t.Fatalf("unique conflict escaped rollback: %+v", out)
		}
	})
	t.Run("reused target remains locked through outer transaction", func(t *testing.T) {
		fixture(t)
		seedTarget()
		pool.SetMaxOpenConns(6)
		defer pool.SetMaxOpenConns(1)
		tx := orm.Begin()
		defer tx.Rollback()
		if err := datascope.PrepareSmartDraftScheduleWrite(ctx, tx.Statement.ConnPool); err != nil {
			t.Fatal(err)
		}
		scope, err := datascope.ResolvePersonalWrite(ctx, tx, 7)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Exec(`SELECT id FROM smart_drafts WHERE id=10 FOR UPDATE`).Error; err != nil {
			t.Fatal(err)
		}
		result, err := scheduleService.WorkSchedule.CreateOnceInTx(ctx, tx, scope, scheduleRequest.WorkScheduleUpsert{ClientKey: "r31-key", Title: "retry", Date: "2030-01-03", Time: "09:15", Type: "announcement"})
		if err != nil || result.ID != 50 {
			t.Fatalf("reuse helper: %+v %v", result, err)
		}
		var writerPID int
		if err := tx.Raw(`SELECT pg_backend_pid()`).Scan(&writerPID).Error; err != nil {
			t.Fatal(err)
		}
		deleter, _ := blockerTx(t)
		defer deleter.Rollback()
		removed := startSQL(t, deleter, `UPDATE work_schedules SET deleted_at=now() WHERE id=50`)
		waitBlocked(t, writerPID, 0, "%UPDATE work_schedules%")
		if err := tx.Commit().Error; err != nil {
			t.Fatal(err)
		}
		if err := removed(); err != nil {
			t.Fatal(err)
		}
		if err := deleter.Rollback(); err != nil {
			t.Fatal(err)
		}
	})
}
