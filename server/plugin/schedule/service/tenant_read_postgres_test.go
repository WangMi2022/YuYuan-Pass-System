package service

import (
	"context"
	"database/sql"
	"os"
	"slices"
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
)

func TestScheduleTenantCalendarReadPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run datascope/verify-postgres.sh with disposable PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scope_schedule_calendar_read; SET search_path = scope_schedule_calendar_read;
		CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL, authority_id bigint);
		CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
		INSERT INTO sys_users VALUES (1,NULL,1,888),(7,NULL,1,888),(8,NULL,1,888);
		INSERT INTO sys_authorities VALUES (888,NULL);`)
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := orm.AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}); err != nil {
		t.Fatal(err)
	}
	previous := global.MAA_DB
	global.MAA_DB = orm
	t.Cleanup(func() { global.MAA_DB = previous })
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
	payload := scheduleRequest.WorkScheduleUpsert{Title: "calendar fixture", Date: "2030-01-04", Time: "09:15", Type: "task", Note: "preserved note"}
	legacy, err := WorkSchedule.Create(ctx, 7, payload)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2030, time.January, 4, 0, 0, 0, 0, time.Local)
	requireError := func(t *testing.T, user uint) {
		t.Helper()
		if rows, err := WorkSchedule.List(ctx, user); err == nil || rows != nil {
			t.Errorf("calendar error returned rows or succeeded: %+v, %v", rows, err)
		}
		if rows, err := WorkSchedule.ListOccurrences(ctx, user, day, day); err == nil || rows != nil {
			t.Errorf("occurrence error returned rows or succeeded: %+v, %v", rows, err)
		}
	}
	t.Run("legacy schema works only with calendar scope disabled", func(t *testing.T) {
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 1 || rows[0].ID != legacy.ID {
			t.Fatalf("legacy read: %+v, %v", rows, err)
		}
		t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "true")
		requireError(t, 7)
	})
	if _, err := datascope.Bootstrap(ctx, pool, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.ExpandSchedule(ctx, pool, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO sys_tenants (id,code,name) VALUES (20,'calendar','fixture');
		INSERT INTO sys_departments (id,tenant_id,code,name,path) VALUES (200,20,'root','fixture','/');
		DELETE FROM sys_user_departments WHERE user_id IN (7,8);
		UPDATE sys_users SET tenant_id=20, primary_department_id=200 WHERE id IN (7,8);
		INSERT INTO sys_user_departments (tenant_id,user_id,department_id,is_primary) VALUES (20,7,200,true),(20,8,200,true);
		UPDATE sys_authorities SET data_scope='all' WHERE authority_id=888;`)
	create := func(user uint, title, date string, recurring bool) uint {
		t.Helper()
		p := payload
		p.Title, p.Date = title, date
		p.Recurrence = scheduleRequest.Recurrence{Enabled: recurring, Mode: model.RecurrenceDaily}
		row, err := WorkSchedule.Create(ctx, user, p)
		if err != nil {
			t.Fatal(err)
		}
		exec("UPDATE work_schedules SET tenant_id=20 WHERE id=$1", row.ID)
		return row.ID
	}
	own := create(7, "own", "2030-01-04", false)
	daily := create(7, "daily", "2030-01-03", true)
	create(8, "peer", "2030-01-04", false)
	wrong := create(7, "wrong tenant", "2030-01-04", false)
	deleted := create(7, "deleted", "2030-01-04", false)
	future := create(7, "future", "2030-01-06", false)
	if err := WorkSchedule.Delete(ctx, 7, deleted); err != nil {
		t.Fatal(err)
	}
	// Deliberately corrupt fixture data without weakening the structure gate.
	tx := orm.Begin()
	if err := tx.Exec("SET LOCAL session_replication_role=replica").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("UPDATE work_schedules SET tenant_id=1 WHERE id=?", wrong).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", " true ")
	checkCalendar := func(t *testing.T) {
		t.Helper()
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]uint, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
			if row.Note != payload.Note || row.Type != payload.Type || row.Time != payload.Time {
				t.Fatalf("response projection changed: %+v", row)
			}
		}
		if !slices.Equal(ids, []uint{daily, own, future}) {
			t.Fatalf("calendar self scope/order: %v", ids)
		}
		occurrences, err := WorkSchedule.ListOccurrences(ctx, 7, day, day.AddDate(0, 0, 1))
		if err != nil || len(occurrences) != 3 {
			t.Fatalf("calendar occurrences: %+v, %v", occurrences, err)
		}
		if occurrences[0].ID != daily || occurrences[1].ID != own || occurrences[2].ID != daily ||
			occurrences[0].Date != "2030-01-04" || occurrences[1].Date != "2030-01-04" || occurrences[2].Date != "2030-01-05" {
			t.Fatalf("inclusive recurring expansion changed: %+v", occurrences)
		}
	}
	t.Run("self scope preserves dates responses and prepared queries", func(t *testing.T) {
		checkCalendar(t)
		global.MAA_DB = orm.Session(&gorm.Session{PrepareStmt: true})
		defer func() { global.MAA_DB = orm }()
		checkCalendar(t)
	})
	t.Run("select-only database role can read but RLS errors do not fall back", func(t *testing.T) {
		exec(`CREATE ROLE maa_calendar_reader NOLOGIN;
			GRANT USAGE ON SCHEMA scope_schedule_calendar_read TO maa_calendar_reader;
			GRANT SELECT ON ALL TABLES IN SCHEMA scope_schedule_calendar_read TO maa_calendar_reader;
			SET ROLE maa_calendar_reader`)
		checkCalendar(t)
		exec("RESET ROLE; ALTER TABLE work_schedules ENABLE ROW LEVEL SECURITY; SET ROLE maa_calendar_reader")
		defer exec("RESET ROLE; ALTER TABLE work_schedules DISABLE ROW LEVEL SECURITY")
		requireError(t, 7)
	})
	t.Run("nested transactions never silently ignore read options", func(t *testing.T) {
		for _, opts := range []*sql.TxOptions{{}, {Isolation: sql.LevelRepeatableRead, ReadOnly: true}} {
			tx := orm.WithContext(ctx).Begin(opts)
			global.MAA_DB = tx
			requireError(t, 7)
			global.MAA_DB = orm
			tx.Rollback()
		}
	})
	t.Run("unknown revoked or structurally unprepared reads fail closed", func(t *testing.T) {
		requireError(t, 0)
		requireError(t, 999)
		exec("UPDATE sys_users SET enable=2 WHERE id=7")
		requireError(t, 7)
		exec("UPDATE sys_users SET enable=1 WHERE id=7; ALTER TABLE work_schedules RENAME COLUMN tenant_id TO unavailable_tenant")
		requireError(t, 7)
		exec("ALTER TABLE work_schedules RENAME COLUMN unavailable_tenant TO tenant_id")
		checkCalendar(t)
	})
	t.Run("calendar read switch does not enable tenant writes", func(t *testing.T) {
		row, err := WorkSchedule.Create(ctx, 7, payload)
		if err != nil {
			t.Fatal(err)
		}
		checkCalendar(t)
		t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uint
		for _, item := range rows {
			ids = append(ids, item.ID)
		}
		if !slices.Contains(ids, legacy.ID) || !slices.Contains(ids, wrong) || !slices.Contains(ids, row.ID) || slices.Contains(ids, deleted) {
			t.Fatalf("default-off compatibility changed: %v", ids)
		}
	})
	t.Run("calendar and tenant dual writes can be enabled independently", func(t *testing.T) {
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		row, err := WorkSchedule.Create(ctx, 7, payload)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range rows {
			if item.ID == row.ID {
				return
			}
		}
		t.Fatal("a verified tenant write was not visible in personal calendar scope")
	})
}
