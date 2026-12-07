package service

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestScheduleTenantSchemaPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	const schema = "scope_schedule_schema"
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
	previous := global.MAA_DB
	global.MAA_DB = orm
	defer func() { global.MAA_DB = previous }()
	for _, flag := range []string{"MAA_SCHEDULE_TENANT_DUAL_WRITE", "MAA_SCHEDULE_TENANT_CALENDAR_READ", "MAA_SCHEDULE_TENANT_CALENDAR_EDIT", "MAA_SCHEDULE_TENANT_INBOX"} {
		t.Setenv(flag, "true")
	}
	fixture := func(t *testing.T) {
		t.Helper()
		activeT = t
		exec(`DROP SCHEMA IF EXISTS scope_schedule_schema CASCADE; CREATE SCHEMA scope_schedule_schema; SET search_path=scope_schedule_schema;
			CREATE TABLE sys_users(id bigint PRIMARY KEY,deleted_at timestamptz,enable integer NOT NULL,authority_id bigint);
			CREATE TABLE sys_authorities(authority_id bigint PRIMARY KEY,deleted_at timestamptz);
			INSERT INTO sys_users VALUES(1,NULL,1,888),(7,NULL,1,888),(8,NULL,1,888);
			INSERT INTO sys_authorities VALUES(888,NULL)`)
		if err := orm.AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}); err != nil {
			t.Fatal(err)
		}
		if _, err := datascope.Bootstrap(ctx, pool, cfg.Database); err != nil {
			t.Fatal(err)
		}
		if _, err := datascope.ExpandSchedule(ctx, pool, cfg.Database); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO sys_tenants(id,code,name) VALUES(20,'schema','fixture');
			INSERT INTO sys_departments(id,tenant_id,code,name,path) VALUES(200,20,'root','fixture','/');
			DELETE FROM sys_user_departments WHERE user_id IN(7,8);
			UPDATE sys_users SET tenant_id=20,primary_department_id=200 WHERE id IN(7,8);
			INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(20,7,200,true),(20,8,200,true);
			UPDATE sys_authorities SET data_scope='all' WHERE authority_id=888;
			INSERT INTO work_schedules(id,user_id,tenant_id,client_key,title,schedule_date,schedule_time,type,created_at)
			VALUES(10,7,20,'r30-own','original','2030-01-05','09:00','task','2029-12-01'),(11,8,20,'r30-peer','peer','2030-01-05','09:00','task','2029-12-01');
			INSERT INTO work_schedule_notifications(id,user_id,tenant_id,schedule_id,title,occurrence_at)
			VALUES(100,7,20,10,'own reminder','2030-01-05 09:00+00'),(101,8,20,11,'peer reminder','2030-01-05 09:00+00')`)
	}
	fingerprint := func() string {
		return scalar(`SELECT jsonb_build_array((SELECT jsonb_agg(to_jsonb(s) ORDER BY id) FROM scope_schedule_schema.work_schedules s),(SELECT jsonb_agg(to_jsonb(n) ORDER BY id) FROM scope_schedule_schema.work_schedule_notifications n))::text`)
	}
	day := time.Date(2030, time.January, 5, 0, 0, 0, 0, time.Local)
	payload := scheduleRequest.WorkScheduleUpsert{Title: "new schedule", Date: "2030-01-05", Time: "09:00", Type: "task"}
	rejectCalendar := func(t *testing.T) {
		t.Helper()
		if rows, err := WorkSchedule.List(ctx, 7); err == nil || rows != nil {
			t.Errorf("unsafe calendar succeeded or returned rows: %+v, %v", rows, err)
		}
		if rows, err := WorkSchedule.ListOccurrences(ctx, 7, day, day); err == nil || rows != nil {
			t.Errorf("unsafe occurrences succeeded or returned rows: %+v, %v", rows, err)
		}
	}
	t.Run("calendar rejects disabled real tenant hidden by active temp tenant", func(t *testing.T) {
		fixture(t)
		exec(`CREATE TEMP TABLE sys_tenants AS SELECT * FROM scope_schedule_schema.sys_tenants; UPDATE scope_schedule_schema.sys_tenants SET status='disabled' WHERE id=20`)
		defer exec(`DROP TABLE pg_temp.sys_tenants`)
		if scalar(`SELECT status FROM sys_tenants WHERE id=20`) != "active" {
			t.Fatal("active temporary shadow missing")
		}
		before, path := fingerprint(), scalar(`SHOW search_path`)
		rejectCalendar(t)
		if fingerprint() != before || scalar(`SHOW search_path`) != path {
			t.Fatal("failed read changed data or leaked transaction search path")
		}
	})
	t.Run("create and retry reject disabled real tenant hidden by active temp tenant", func(t *testing.T) {
		fixture(t)
		exec(`CREATE TEMP TABLE sys_tenants AS SELECT * FROM scope_schedule_schema.sys_tenants; UPDATE scope_schedule_schema.sys_tenants SET status='disabled' WHERE id=20`)
		defer exec(`DROP TABLE pg_temp.sys_tenants`)
		before, path := fingerprint(), scalar(`SHOW search_path`)
		if row, err := WorkSchedule.Create(ctx, 7, payload); err == nil || row.ID != 0 {
			t.Errorf("unsafe create succeeded or returned a row: %+v, %v", row, err)
		}
		retry := payload
		retry.ClientKey = "r30-own"
		if row, err := WorkSchedule.CreateOnce(ctx, 7, retry); err == nil || row.ID != 0 {
			t.Errorf("unsafe retry succeeded or returned a row: %+v, %v", row, err)
		}
		if fingerprint() != before || scalar(`SHOW search_path`) != path {
			t.Error("failed write changed data or leaked transaction search path")
		}
	})
	t.Run("all personal paths use real tables ahead of temp shadows", func(t *testing.T) {
		fixture(t)
		tables := []string{"sys_tenants", "sys_departments", "sys_user_departments", "sys_users", "work_schedules", "work_schedule_notifications"}
		for _, table := range tables {
			exec(`CREATE TEMP TABLE ` + table + ` AS SELECT * FROM scope_schedule_schema.` + table)
			defer exec(`DROP TABLE pg_temp.` + table)
		}
		exec(`UPDATE pg_temp.sys_tenants SET status='disabled'; UPDATE pg_temp.work_schedules SET title='shadow'; UPDATE pg_temp.work_schedule_notifications SET title='shadow reminder'`)
		path := scalar(`SHOW search_path`)
		tempBefore := scalar(`SELECT jsonb_build_array((SELECT jsonb_agg(to_jsonb(s) ORDER BY id) FROM pg_temp.work_schedules s),(SELECT jsonb_agg(to_jsonb(n) ORDER BY id) FROM pg_temp.work_schedule_notifications n))::text`)
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil || len(rows) != 1 || rows[0].ID != 10 || rows[0].Title != "original" {
			t.Fatalf("real calendar: %+v, %v", rows, err)
		}
		inbox, err := WorkSchedule.Notifications(ctx, 7, 12)
		if err != nil || inbox.UnreadCount != 1 || len(inbox.List) != 1 || inbox.List[0].ID != 100 || inbox.List[0].Title != "own reminder" {
			t.Fatalf("real inbox: %+v, %v", inbox, err)
		}
		if err := WorkSchedule.MarkNotificationRead(ctx, 7, 100); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE scope_schedule_schema.work_schedule_notifications SET read_at=NULL WHERE id=100`)
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err != nil {
			t.Fatal(err)
		}
		if inbox, err := WorkSchedule.Notifications(ctx, 7, 12); err != nil || inbox.UnreadCount != 0 || len(inbox.List) != 0 {
			t.Fatalf("marked real inbox: %+v, %v", inbox, err)
		}
		created, err := WorkSchedule.Create(ctx, 7, payload)
		if err != nil || created.ID == 0 {
			t.Fatalf("real create: %+v, %v", created, err)
		}
		retry := payload
		retry.ClientKey = "r30-own"
		if row, err := WorkSchedule.CreateOnce(ctx, 7, retry); err != nil || row.ID != 10 || row.Title != "original" {
			t.Fatalf("real retry: %+v, %v", row, err)
		}
		update := payload
		update.ID, update.Title = 10, "updated real"
		if row, err := WorkSchedule.Update(ctx, 7, update); err != nil || row.ID != 10 || row.Title != update.Title {
			t.Fatalf("real update: %+v, %v", row, err)
		}
		if err := WorkSchedule.Delete(ctx, 7, created.ID); err != nil {
			t.Fatal(err)
		}
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 1 || rows[0].Title != update.Title {
			t.Fatalf("real mutations: %+v, %v", rows, err)
		}
		if scalar(`SELECT jsonb_build_array((SELECT jsonb_agg(to_jsonb(s) ORDER BY id) FROM pg_temp.work_schedules s),(SELECT jsonb_agg(to_jsonb(n) ORDER BY id) FROM pg_temp.work_schedule_notifications n))::text`) != tempBefore || scalar(`SHOW search_path`) != path {
			t.Fatal("operation touched temporary rows or leaked transaction search path")
		}
	})
	t.Run("worker scans real parents globally and preserves unknown ownership", func(t *testing.T) {
		fixture(t)
		exec(`DELETE FROM work_schedule_notifications;
			INSERT INTO work_schedules(id,user_id,client_key,title,schedule_date,schedule_time,type) VALUES(12,1,'r30-legacy','legacy','2030-01-05','09:00','task');
			UPDATE sys_users SET enable=2 WHERE id=7;
			CREATE TEMP TABLE work_schedules AS SELECT * FROM scope_schedule_schema.work_schedules WHERE false;
			CREATE TEMP TABLE work_schedule_notifications AS SELECT * FROM scope_schedule_schema.work_schedule_notifications WHERE false`)
		defer exec(`DROP TABLE pg_temp.work_schedule_notifications, pg_temp.work_schedules`)
		path := scalar(`SHOW search_path`)
		rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour))
		if err != nil || len(rows) != 3 {
			t.Fatalf("global real worker: %+v, %v", rows, err)
		}
		for i, want := range []uint{10, 11, 12} {
			if rows[i].ScheduleID != want {
				t.Fatalf("worker parent order: %+v", rows)
			}
		}
		if scalar(`SELECT jsonb_agg(tenant_id ORDER BY schedule_id)::text FROM scope_schedule_schema.work_schedule_notifications`) != "[20, 20, null]" {
			t.Fatal("worker inferred ownership instead of inheriting exact parents")
		}
		if retry, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour)); err != nil || len(retry) != 0 {
			t.Fatalf("worker retry: %+v, %v", retry, err)
		}
		if scalar(`SELECT count(*)::text FROM pg_temp.work_schedule_notifications`) != "0" || scalar(`SHOW search_path`) != path {
			t.Fatal("worker touched temporary rows or leaked transaction search path")
		}
	})
	rejectPersonal := func(t *testing.T) {
		t.Helper()
		rejectCalendar(t)
		if inbox, err := WorkSchedule.Notifications(ctx, 7, 12); err == nil || inbox.UnreadCount != 0 || len(inbox.List) != 0 {
			t.Errorf("unsafe inbox returned data: %+v, %v", inbox, err)
		}
		if row, err := WorkSchedule.Create(ctx, 7, payload); err == nil || row.ID != 0 {
			t.Errorf("unsafe create: %+v, %v", row, err)
		}
		retry := payload
		retry.ClientKey = "r30-own"
		if row, err := WorkSchedule.CreateOnce(ctx, 7, retry); err == nil || row.ID != 0 {
			t.Errorf("unsafe retry: %+v, %v", row, err)
		}
		update := payload
		update.ID = 10
		if row, err := WorkSchedule.Update(ctx, 7, update); err == nil || row.ID != 0 {
			t.Errorf("unsafe update: %+v, %v", row, err)
		}
		for name, call := range map[string]func() error{
			"delete":   func() error { return WorkSchedule.Delete(ctx, 7, 10) },
			"mark":     func() error { return WorkSchedule.MarkNotificationRead(ctx, 7, 100) },
			"mark all": func() error { return WorkSchedule.MarkAllNotificationsRead(ctx, 7) },
		} {
			if err := call(); err == nil {
				t.Errorf("unsafe %s succeeded", name)
			}
		}
	}
	for _, tc := range []struct{ table, revoke string }{
		{"sys_departments", `UPDATE scope_schedule_schema.sys_departments SET status='disabled' WHERE id=200`},
		{"sys_user_departments", `DELETE FROM scope_schedule_schema.sys_user_departments WHERE user_id=7`},
		{"sys_users", `UPDATE scope_schedule_schema.sys_users SET enable=2 WHERE id=7`},
	} {
		t.Run("invalid real "+tc.table+" cannot be replaced by temp authorization", func(t *testing.T) {
			fixture(t)
			exec(`CREATE TEMP TABLE ` + tc.table + ` AS SELECT * FROM scope_schedule_schema.` + tc.table)
			defer exec(`DROP TABLE pg_temp.` + tc.table)
			exec(tc.revoke)
			before, path := fingerprint(), scalar(`SHOW search_path`)
			rejectPersonal(t)
			if fingerprint() != before || scalar(`SHOW search_path`) != path {
				t.Fatal("rejected actor changed data or session path")
			}
		})
	}
	for _, shadow := range []string{"later schema", "temporary schema"} {
		t.Run("missing current table cannot borrow from "+shadow, func(t *testing.T) {
			fixture(t)
			exec(`CREATE SCHEMA scope_schedule_schema_later`)
			defer exec(`DROP SCHEMA scope_schedule_schema_later CASCADE`)
			if shadow == "temporary schema" {
				exec(`CREATE TEMP TABLE sys_tenants AS SELECT * FROM scope_schedule_schema.sys_tenants`)
				defer exec(`DROP TABLE pg_temp.sys_tenants`)
			} else {
				exec(`SET search_path=scope_schedule_schema,scope_schedule_schema_later`)
			}
			exec(`ALTER TABLE scope_schedule_schema.sys_tenants SET SCHEMA scope_schedule_schema_later`)
			before, path := fingerprint(), scalar(`SHOW search_path`)
			rejectPersonal(t)
			if rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour)); err == nil || rows != nil {
				t.Errorf("worker borrowed schema: %+v, %v", rows, err)
			}
			if fingerprint() != before || scalar(`SHOW search_path`) != path {
				t.Fatal("rejected schema changed data or session path")
			}
		})
	}
	for _, tc := range []struct{ name, path string }{
		{"empty", ""}, {"catalog", "pg_catalog,scope_schedule_schema"},
		{"information", "information_schema,scope_schedule_schema"}, {"temporary", "pg_temp,scope_schedule_schema"},
	} {
		t.Run("rejects "+tc.name+" current schema", func(t *testing.T) {
			fixture(t)
			exec(`CREATE TEMP TABLE r30_temp_probe (id integer)`)
			defer exec(`DROP TABLE pg_temp.r30_temp_probe`)
			exec(`SELECT pg_catalog.set_config('search_path',$1,false)`, tc.path)
			before := fingerprint()
			rejectPersonal(t)
			if rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour)); err == nil || rows != nil {
				t.Errorf("worker accepted invalid schema: %+v, %v", rows, err)
			}
			if fingerprint() != before || scalar(`SHOW search_path`) != tc.path {
				t.Fatal("rejected schema changed data or session path")
			}
		})
	}
	t.Run("quoted schema supports prepared reads writes and session restoration", func(t *testing.T) {
		fixture(t)
		quoted := pgx.Identifier{`r30 "quoted.schema`}.Sanitize()
		exec(`ALTER SCHEMA scope_schedule_schema RENAME TO ` + quoted)
		defer exec(`ALTER SCHEMA ` + quoted + ` RENAME TO scope_schedule_schema`)
		exec(`SELECT pg_catalog.set_config('search_path',$1,false)`, quoted+`, public`)
		global.MAA_DB = orm.Session(&gorm.Session{PrepareStmt: true})
		defer func() { global.MAA_DB = orm }()
		path := scalar(`SHOW search_path`)
		for i := 0; i < 2; i++ {
			if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 1 || rows[0].ID != 10 {
				t.Fatalf("prepared quoted calendar: %+v, %v", rows, err)
			}
			if inbox, err := WorkSchedule.Notifications(ctx, 7, 12); err != nil || len(inbox.List) != 1 || inbox.List[0].ID != 100 {
				t.Fatalf("prepared quoted inbox: %+v, %v", inbox, err)
			}
		}
		created, err := WorkSchedule.Create(ctx, 7, payload)
		if err != nil || created.ID == 0 {
			t.Fatalf("prepared quoted create: %+v, %v", created, err)
		}
		if err := WorkSchedule.Delete(ctx, 7, created.ID); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE ` + quoted + `.sys_tenants SET status='disabled' WHERE id=20`)
		rejectCalendar(t)
		if scalar(`SHOW search_path`) != path {
			t.Fatal("prepared transaction leaked its quoted path")
		}
	})
	t.Run("select only role reads valid schema without write grants", func(t *testing.T) {
		fixture(t)
		exec(`DO $$ BEGIN IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname='r30_schema_reader') THEN CREATE ROLE r30_schema_reader NOLOGIN; END IF; END $$;
			GRANT USAGE ON SCHEMA scope_schedule_schema TO r30_schema_reader;
			GRANT SELECT ON ALL TABLES IN SCHEMA scope_schedule_schema TO r30_schema_reader;
			SET search_path=scope_schedule_schema,public;
			SET ROLE r30_schema_reader`)
		defer exec(`RESET ROLE`)
		path := scalar(`SHOW search_path`)
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 1 || rows[0].ID != 10 {
			t.Fatalf("select only calendar: %+v, %v", rows, err)
		}
		if inbox, err := WorkSchedule.Notifications(ctx, 7, 12); err != nil || len(inbox.List) != 1 || inbox.List[0].ID != 100 {
			t.Fatalf("select only inbox: %+v, %v", inbox, err)
		}
		if scalar(`SHOW search_path`) != path {
			t.Fatal("read transaction leaked its path")
		}
	})
}
