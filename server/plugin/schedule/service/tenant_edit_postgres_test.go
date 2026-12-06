package service

import (
	"context"
	"database/sql"
	"errors"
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

func tenantEditPayload(id uint) scheduleRequest.WorkScheduleUpsert {
	return scheduleRequest.WorkScheduleUpsert{ID: id, ClientKey: "ignored-client-key", Title: " changed ", Date: "2030-01-05", Time: "09:00", Type: "meeting", Note: " detail ", Recurrence: scheduleRequest.Recurrence{Enabled: true, Mode: model.RecurrenceDaily, Weekdays: []int{3, 1, 3}, MonthDays: []int{20, 5, 20}}}
}

func TestScheduleTenantCalendarEditPostgres(t *testing.T) {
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
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scope_schedule_tenant_edit; SET search_path=scope_schedule_tenant_edit;
		CREATE TABLE sys_users(id bigint PRIMARY KEY,deleted_at timestamptz,enable integer NOT NULL,authority_id bigint);
		CREATE TABLE sys_authorities(authority_id bigint PRIMARY KEY,deleted_at timestamptz);
		INSERT INTO sys_users VALUES(1,NULL,1,888),(7,NULL,1,888),(8,NULL,1,888);
		INSERT INTO sys_authorities VALUES(888,NULL)`)
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := orm.AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}); err != nil {
		t.Fatal(err)
	}
	previous := global.MAA_DB
	global.MAA_DB = orm
	defer func() { global.MAA_DB = previous }()
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_EDIT", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "")
	requireError := func(t *testing.T, user uint) {
		t.Helper()
		if r, err := WorkSchedule.Update(ctx, user, tenantEditPayload(10)); err == nil || r.ID != 0 {
			t.Errorf("update must fail without returning a row: %+v, %v", r, err)
		}
		if err := WorkSchedule.Delete(ctx, user, 10); err == nil {
			t.Error("delete bypassed required scope")
		}
	}
	t.Run("unexpanded schema rejects calendar edits", func(t *testing.T) { requireError(t, 7) })
	if _, err := datascope.Bootstrap(ctx, pool, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.ExpandSchedule(ctx, pool, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO sys_tenants(id,code,name) VALUES(20,'edit','fixture');
		INSERT INTO sys_departments(id,tenant_id,code,name,path) VALUES(200,20,'root','fixture','/');
		DELETE FROM sys_user_departments WHERE user_id IN(7,8);
		UPDATE sys_users SET tenant_id=20,primary_department_id=200 WHERE id IN(7,8);
		INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(20,7,200,true),(20,8,200,true);
		UPDATE sys_authorities SET data_scope='all' WHERE authority_id=888`)
	reset := func(t *testing.T) {
		t.Helper()
		err := orm.Transaction(func(tx *gorm.DB) error {
			return tx.Exec(`SET LOCAL session_replication_role=replica;
			DELETE FROM work_schedule_notifications; DELETE FROM work_schedules;
			INSERT INTO work_schedules(id,user_id,tenant_id,client_key,title,schedule_date,schedule_time,type,created_at,deleted_at)
			SELECT id,uid,tenant,'parent-'||id,'original-'||id,'2030-01-05','09:00','task','2029-12-01 00:00:00+00',CASE WHEN gone THEN CURRENT_TIMESTAMP END
			FROM(VALUES(10,7,20,false),(11,8,20,false),(12,7,NULL,false),(13,7,1,false),(14,7,20,true),(15,1,1,false),(16,7,20,false))AS f(id,uid,tenant,gone);
			INSERT INTO work_schedule_notifications(id,user_id,tenant_id,schedule_id,title,occurrence_at,read_at,deleted_at)
			SELECT id,uid,tenant,parent,'reminder-'||id,
			'2030-01-05 09:00:00+00'::timestamptz+CASE WHEN id<=102 THEN (id-100)*interval '1 day' ELSE id*interval '1 minute' END,
			CASE WHEN id=101 THEN CURRENT_TIMESTAMP END,CASE WHEN id=102 THEN CURRENT_TIMESTAMP END
			FROM(VALUES(100,7,20,10),(101,7,20,10),(102,7,20,10),(103,8,20,11),(104,1,1,15),(105,7,NULL,10),(106,7,1,10),(107,8,20,10),(108,7,20,16))AS f(id,uid,tenant,parent)`).Error
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	assertTitle := func(t *testing.T, id uint, want string) {
		t.Helper()
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.ID == id {
				if r.Title != want {
					t.Fatalf("schedule %d title=%q want %q", id, r.Title, want)
				}
				return
			}
		}
		t.Fatalf("schedule %d missing", id)
	}
	t.Run("only the verified tenant owner may update or delete", func(t *testing.T) {
		reset(t)
		for _, id := range []uint{11, 12, 13, 14, 15, 999} {
			if r, err := WorkSchedule.Update(ctx, 7, tenantEditPayload(id)); !errors.Is(err, gorm.ErrRecordNotFound) || r.ID != 0 {
				t.Errorf("update unavailable %d: %+v, %v", id, r, err)
			}
			if err := WorkSchedule.Delete(ctx, 7, id); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Errorf("delete unavailable %d: %v", id, err)
			}
		}
		assertTitle(t, 10, "original-10")
		assertScheduleInbox(t, 7, 12, 2, 108, 100)
		assertScheduleInbox(t, 8, 12, 1, 103)
		assertScheduleInbox(t, 1, 12, 1, 104)
	})
	t.Run("update returns committed fields preserves retry key and clears every owned occurrence", func(t *testing.T) {
		reset(t)
		exec("DELETE FROM work_schedule_notifications WHERE id>102; DELETE FROM work_schedules WHERE id<>10")
		r, err := WorkSchedule.Update(ctx, 7, tenantEditPayload(10))
		if err != nil || r.ID != 10 || r.Title != "changed" || r.Type != "meeting" || r.Note != "detail" || r.Date != "2030-01-05" || r.Time != "09:00" || !r.Recurrence.Enabled || r.Recurrence.Mode != model.RecurrenceDaily || !slices.Equal(r.Recurrence.Weekdays, []int{1, 3}) || !slices.Equal(r.Recurrence.MonthDays, []int{5, 20}) || !r.CreatedAt.Equal(time.Date(2029, 12, 1, 0, 0, 0, 0, time.UTC)) || r.UpdatedAt.IsZero() {
			t.Fatalf("updated response: %+v, %v", r, err)
		}
		assertTitle(t, 10, "changed")
		assertScheduleInbox(t, 7, 12, 0)
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		retry := tenantEditPayload(0)
		retry.ClientKey = "parent-10"
		if r, err := WorkSchedule.CreateOnce(ctx, 7, retry); err != nil || r.ID != 10 {
			t.Fatalf("edit changed retry key or tenant: %+v, %v", r, err)
		}
		for day := 5; day <= 7; day++ {
			created, err := WorkSchedule.ScanDueNotifications(ctx, time.Date(2030, 1, day, 9, 0, 0, 0, time.Local))
			if err != nil || len(created) != 1 || created[0].ScheduleID != 10 || created[0].Title != "changed" {
				t.Fatalf("read/soft-deleted occurrence key not released on day %d: %+v, %v", day, created, err)
			}
		}
		if err := WorkSchedule.Delete(ctx, 7, 10); err != nil {
			t.Fatal(err)
		}
		if err := WorkSchedule.Delete(ctx, 7, 10); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("deleted parent remains actionable: %v", err)
		}
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil || len(rows) != 0 {
			t.Fatalf("deleted calendar: %+v, %v", rows, err)
		}
		exec("UPDATE work_schedules SET deleted_at=NULL WHERE id=10")
		assertScheduleInbox(t, 7, 12, 0)
	})
	t.Run("cleanup preserves unknown and different owners while including own soft deletions", func(t *testing.T) {
		reset(t)
		if _, err := WorkSchedule.Update(ctx, 7, tenantEditPayload(10)); err != nil {
			t.Fatal(err)
		}
		assertScheduleInbox(t, 7, 12, 1, 108)
		assertScheduleInbox(t, 8, 12, 1, 103)
		assertScheduleInbox(t, 1, 12, 1, 104)
		exec("UPDATE work_schedule_notifications SET tenant_id=20 WHERE id IN(105,106); UPDATE work_schedule_notifications SET schedule_id=11 WHERE id=107")
		assertScheduleInbox(t, 7, 12, 3, 108, 106, 105)
		assertScheduleInbox(t, 8, 12, 2, 107, 103)
	})
	t.Run("prepared statements preserve the edit contract", func(t *testing.T) {
		reset(t)
		global.MAA_DB = orm.Session(&gorm.Session{PrepareStmt: true})
		defer func() { global.MAA_DB = orm }()
		if _, err := WorkSchedule.Update(ctx, 7, tenantEditPayload(10)); err != nil {
			t.Fatal(err)
		}
		assertTitle(t, 10, "changed")
		if err := WorkSchedule.Delete(ctx, 7, 10); err != nil {
			t.Fatal(err)
		}
		assertScheduleInbox(t, 7, 12, 1, 108)
	})
	t.Run("invalid actors nested transactions incomplete structures and cancellation fail closed", func(t *testing.T) {
		reset(t)
		requireError(t, 0)
		requireError(t, 999)
		exec("UPDATE sys_users SET enable=2 WHERE id=7")
		requireError(t, 7)
		exec("UPDATE sys_users SET enable=1 WHERE id=7")
		exec("DELETE FROM sys_user_departments WHERE user_id=7")
		requireError(t, 7)
		exec("INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(20,7,200,true)")
		for _, opts := range []*sql.TxOptions{{}, {Isolation: sql.LevelRepeatableRead, ReadOnly: true}} {
			tx := orm.Begin(opts)
			global.MAA_DB = tx
			requireError(t, 7)
			global.MAA_DB = orm
			tx.Rollback()
		}
		exec("ALTER TABLE work_schedule_notifications DROP CONSTRAINT work_schedule_notifications_pkey")
		requireError(t, 7)
		exec("ALTER TABLE work_schedule_notifications ADD PRIMARY KEY(id)")
		cancelled, stop := context.WithCancel(ctx)
		stop()
		if r, err := WorkSchedule.Update(cancelled, 7, tenantEditPayload(10)); err == nil || r.ID != 0 {
			t.Fatalf("cancelled update: %+v, %v", r, err)
		}
		if err := WorkSchedule.Delete(cancelled, 7, 10); err == nil {
			t.Fatal("cancelled delete succeeded")
		}
		assertTitle(t, 10, "original-10")
		assertScheduleInbox(t, 7, 12, 2, 108, 100)
	})
	t.Run("failed reminder deletion rolls back the parent update and soft deletion", func(t *testing.T) {
		reset(t)
		exec(`CREATE ROLE maa_tenant_calendar_editor NOLOGIN; GRANT USAGE ON SCHEMA scope_schedule_tenant_edit TO maa_tenant_calendar_editor;
			GRANT SELECT,UPDATE ON ALL TABLES IN SCHEMA scope_schedule_tenant_edit TO maa_tenant_calendar_editor; SET ROLE maa_tenant_calendar_editor`)
		defer exec("RESET ROLE")
		requireError(t, 7)
		assertTitle(t, 10, "original-10")
		assertScheduleInbox(t, 7, 12, 2, 108, 100)
		exec("RESET ROLE; GRANT DELETE ON work_schedule_notifications TO maa_tenant_calendar_editor; ALTER TABLE work_schedules ENABLE ROW LEVEL SECURITY; SET ROLE maa_tenant_calendar_editor")
		defer exec("RESET ROLE; ALTER TABLE work_schedules DISABLE ROW LEVEL SECURITY")
		requireError(t, 7)
	})
	t.Run("calendar edit switch does not enable reads creation or worker scoping", func(t *testing.T) {
		reset(t)
		t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
		t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "")
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uint
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		if !slices.Contains(ids, 12) || !slices.Contains(ids, 13) {
			t.Fatalf("edit switch changed calendar reads: %v", ids)
		}
		created, err := WorkSchedule.Create(ctx, 7, scheduleRequest.WorkScheduleUpsert{ClientKey: "independent", Title: "new", Date: "2030-01-05", Time: "09:00", Type: "task"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := WorkSchedule.Update(ctx, 7, tenantEditPayload(created.ID)); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("edit switch implicitly enabled creation dual write: %v", err)
		}
		if err := WorkSchedule.Delete(ctx, 7, created.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("legacy creation unexpectedly acquired ownership: %v", err)
		}
		reminders, err := WorkSchedule.ScanDueNotifications(ctx, time.Date(2030, 1, 5, 9, 0, 0, 0, time.Local))
		if err != nil {
			t.Fatal(err)
		}
		users := map[uint]bool{}
		for _, r := range reminders {
			users[r.UserID] = true
		}
		if !users[1] || !users[7] || !users[8] {
			t.Fatalf("edit switch changed global worker: %v", users)
		}
	})
	t.Run("concurrent calendar edit boundaries", func(t *testing.T) {
		verifyTenantCalendarEditConcurrency(t, ctx, pool, cfg, reset)
	})
}
