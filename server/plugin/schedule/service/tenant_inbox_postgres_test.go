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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestScheduleTenantInboxPostgres(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scope_schedule_tenant_inbox; SET search_path=scope_schedule_tenant_inbox;
		CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL, authority_id bigint);
		CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
		INSERT INTO sys_users VALUES (1,NULL,1,888),(7,NULL,1,888),(8,NULL,1,888);
		INSERT INTO sys_authorities VALUES (888,NULL)`)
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
	t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "")
	requireError := func(t *testing.T, user uint) {
		t.Helper()
		if r, err := WorkSchedule.Notifications(ctx, user, 12); err == nil || r.UnreadCount != 0 || len(r.List) != 0 {
			t.Errorf("inbox must fail without returning partial results: %+v, %v", r, err)
		}
		if err := WorkSchedule.MarkNotificationRead(ctx, user, 100); err == nil {
			t.Error("single mark bypassed required scope")
		}
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, user); err == nil {
			t.Error("mark-all bypassed required scope")
		}
	}
	t.Run("unexpanded schema rejects all inbox operations", func(t *testing.T) {
		requireError(t, 7)
	})
	if _, err := datascope.Bootstrap(ctx, pool, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.ExpandSchedule(ctx, pool, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO sys_tenants (id,code,name) VALUES (20,'inbox','fixture');
		INSERT INTO sys_departments (id,tenant_id,code,name,path) VALUES (200,20,'root','fixture','/');
		DELETE FROM sys_user_departments WHERE user_id IN (7,8);
		UPDATE sys_users SET tenant_id=20, primary_department_id=200 WHERE id IN (7,8);
		INSERT INTO sys_user_departments (tenant_id,user_id,department_id,is_primary) VALUES (20,7,200,true),(20,8,200,true);
		UPDATE sys_authorities SET data_scope='all' WHERE authority_id=888`)
	reset := func(t *testing.T) {
		t.Helper()
		// Corrupt historical fixtures without weakening the structural contract.
		err := orm.Transaction(func(tx *gorm.DB) error {
			return tx.Exec(`SET LOCAL session_replication_role=replica;
				DELETE FROM work_schedule_notifications; DELETE FROM work_schedules;
				INSERT INTO work_schedules (id,user_id,tenant_id,client_key,title,schedule_date,schedule_time,type,deleted_at) VALUES
				(10,7,20,'own','own','2030-01-05','09:00','task',NULL),
				(11,8,20,'peer','peer','2030-01-05','09:00','task',NULL),
				(12,7,NULL,'unknown','unknown','2030-01-05','09:00','task',NULL),
				(13,7,1,'wrong','wrong','2030-01-05','09:00','task',NULL),
				(14,7,20,'deleted','deleted','2030-01-05','09:00','task',CURRENT_TIMESTAMP),
				(15,1,1,'other','other','2030-01-05','09:00','task',NULL),
				(16,7,20,'later','later','2030-01-05','09:00','task',NULL);
				INSERT INTO work_schedule_notifications (id,user_id,tenant_id,schedule_id,title,content,occurrence_at,read_at,deleted_at)
				SELECT id,uid,tenant,parent,'reminder-'||id,'message-'||id,'2030-01-05 09:00:00+00'::timestamptz + id*interval '1 minute',
				CASE WHEN is_read THEN '2030-01-05 11:00:00+00'::timestamptz END,
				CASE WHEN is_deleted THEN CURRENT_TIMESTAMP END
				FROM (VALUES
				(100,7,20,10,false,false),(101,7,20,16,false,false),(102,7,20,10,true,false),
				(103,7,NULL,10,false,false),(104,7,1,10,false,false),(105,7,20,11,false,false),
				(106,7,20,12,false,false),(107,7,20,13,false,false),(108,7,20,14,false,false),
				(109,7,20,999,false,false),(110,8,20,11,false,false),(111,1,1,15,false,false),
				(112,7,20,10,false,true),(113,7,20,11,true,false)
				) AS f(id,uid,tenant,parent,is_read,is_deleted)`).Error
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Run("tenant and exact parent scope applies to count list and marks", func(t *testing.T) {
		reset(t)
		assertScheduleInbox(t, 7, 1, 2, 101)
		assertScheduleInbox(t, 7, 12, 2, 101, 100)
		assertScheduleInbox(t, 8, 12, 1, 110)
		assertScheduleInbox(t, 1, 12, 1, 111)
		result, err := WorkSchedule.Notifications(ctx, 7, 0)
		if err != nil || len(result.List) != 2 || result.List[0].Title != "reminder-101" || result.List[0].Content != "message-101" || result.List[0].ScheduleID != 16 || result.List[0].IsRead {
			t.Fatalf("response projection/default limit: %+v, %v", result, err)
		}
		for _, id := range []uint{103, 104, 105, 106, 107, 108, 109, 110, 111, 112, 113, 999} {
			if err := WorkSchedule.MarkNotificationRead(ctx, 7, id); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Errorf("mark unavailable %d: %v", id, err)
			}
		}
		for _, id := range []uint{101, 101, 102} {
			if err := WorkSchedule.MarkNotificationRead(ctx, 7, id); err != nil {
				t.Fatal(err)
			}
		}
		assertScheduleInbox(t, 7, 1, 1, 100)
		for range 2 {
			if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err != nil {
				t.Fatal(err)
			}
		}
		assertScheduleInbox(t, 7, 12, 0)
		assertScheduleInbox(t, 8, 12, 1, 110)
		assertScheduleInbox(t, 1, 12, 1, 111)
		exec(`UPDATE work_schedule_notifications SET schedule_id=10, tenant_id=20, deleted_at=NULL WHERE id BETWEEN 103 AND 109 OR id=112`)
		assertScheduleInbox(t, 7, 12, 8, 112, 109, 108, 107, 106, 105, 104, 103)
	})
	t.Run("prepared reads and mutations use the same contract", func(t *testing.T) {
		reset(t)
		global.MAA_DB = orm.Session(&gorm.Session{PrepareStmt: true})
		defer func() { global.MAA_DB = orm }()
		assertScheduleInbox(t, 7, 1, 2, 101)
		if err := WorkSchedule.MarkNotificationRead(ctx, 7, 101); err != nil {
			t.Fatal(err)
		}
		assertScheduleInbox(t, 7, 1, 1, 100)
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err != nil {
			t.Fatal(err)
		}
		assertScheduleInbox(t, 7, 12, 0)
	})
	t.Run("read-only role and RLS never produce a partial successful inbox", func(t *testing.T) {
		reset(t)
		exec(`CREATE ROLE maa_tenant_inbox_reader NOLOGIN;
			GRANT USAGE ON SCHEMA scope_schedule_tenant_inbox TO maa_tenant_inbox_reader;
			GRANT SELECT ON ALL TABLES IN SCHEMA scope_schedule_tenant_inbox TO maa_tenant_inbox_reader;
			SET ROLE maa_tenant_inbox_reader`)
		defer exec("RESET ROLE")
		assertScheduleInbox(t, 7, 1, 2, 101)
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err == nil {
			t.Fatal("SELECT-only role updated read state")
		}
		exec("RESET ROLE; ALTER TABLE work_schedule_notifications ENABLE ROW LEVEL SECURITY; SET ROLE maa_tenant_inbox_reader")
		defer exec("RESET ROLE; ALTER TABLE work_schedule_notifications DISABLE ROW LEVEL SECURITY")
		requireError(t, 7)
	})
	t.Run("invalid actor nested transaction and incomplete inbox are rejected", func(t *testing.T) {
		reset(t)
		requireError(t, 0)
		requireError(t, 999)
		exec("UPDATE sys_users SET enable=2 WHERE id=7")
		requireError(t, 7)
		exec("UPDATE sys_users SET enable=1 WHERE id=7")
		for _, opts := range []*sql.TxOptions{{}, {Isolation: sql.LevelRepeatableRead, ReadOnly: true}} {
			tx := orm.Begin(opts)
			global.MAA_DB = tx
			requireError(t, 7)
			global.MAA_DB = orm
			tx.Rollback()
		}
		exec("ALTER TABLE work_schedule_notifications DROP CONSTRAINT work_schedule_notifications_pkey")
		requireError(t, 7)
		exec("ALTER TABLE work_schedule_notifications ADD PRIMARY KEY (id)")
		exec("ALTER TABLE work_schedule_notifications RENAME COLUMN read_at TO unavailable_read_at")
		requireError(t, 7)
		exec("ALTER TABLE work_schedule_notifications RENAME COLUMN unavailable_read_at TO read_at")
	})
	t.Run("mark-all errors roll back earlier changes", func(t *testing.T) {
		reset(t)
		exec(`ALTER TABLE work_schedule_notifications ADD CONSTRAINT inbox_fixture_reject_mark CHECK (id<>101 OR read_at IS NULL)`)
		defer exec("ALTER TABLE work_schedule_notifications DROP CONSTRAINT inbox_fixture_reject_mark")
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err == nil {
			t.Fatal("expected failed mark-all")
		}
		assertScheduleInbox(t, 7, 12, 2, 101, 100)
	})
	t.Run("inbox switch leaves legacy calendar and global worker independent", func(t *testing.T) {
		reset(t)
		rows, err := WorkSchedule.List(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uint
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		if !slices.Contains(ids, 12) || !slices.Contains(ids, 13) {
			t.Fatalf("inbox switch changed calendar: %v", ids)
		}
		created, err := WorkSchedule.ScanDueNotifications(ctx, time.Date(2030, time.January, 5, 9, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		users := map[uint]bool{}
		for _, row := range created {
			users[row.UserID] = true
		}
		if !users[1] || !users[7] || !users[8] {
			t.Fatalf("inbox switch narrowed global worker: %v", users)
		}
		assertScheduleInbox(t, 7, 1, 2, 101)
		t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "")
		inbox, err := WorkSchedule.Notifications(ctx, 7, 50)
		if err != nil || inbox.UnreadCount <= 2 {
			t.Fatalf("default-off legacy visibility changed: %+v, %v", inbox, err)
		}
	})
	t.Run("mark-all is not limited by the inbox page size", func(t *testing.T) {
		reset(t)
		exec(`INSERT INTO work_schedule_notifications (id,user_id,tenant_id,schedule_id,title,occurrence_at)
			SELECT id,7,20,10,'bulk','2030-01-05 09:00:00+00'::timestamptz + id*interval '1 minute'
			FROM generate_series(200,260) AS id`)
		assertScheduleInbox(t, 7, 1, 63, 260)
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err != nil {
			t.Fatal(err)
		}
		assertScheduleInbox(t, 7, 12, 0)
	})
	t.Run("cancelled calls fail without changing the inbox", func(t *testing.T) {
		reset(t)
		cancelled, stop := context.WithCancel(ctx)
		stop()
		if r, err := WorkSchedule.Notifications(cancelled, 7, 1); err == nil || r.UnreadCount != 0 || len(r.List) != 0 {
			t.Fatalf("cancelled list: %+v, %v", r, err)
		}
		if err := WorkSchedule.MarkNotificationRead(cancelled, 7, 100); err == nil {
			t.Fatal("cancelled mark succeeded")
		}
		if err := WorkSchedule.MarkAllNotificationsRead(cancelled, 7); err == nil {
			t.Fatal("cancelled mark-all succeeded")
		}
		assertScheduleInbox(t, 7, 12, 2, 101, 100)
	})
	t.Run("concurrent changes respect the snapshot and parent-first locks", func(t *testing.T) {
		verifyTenantInboxConcurrency(t, ctx, pool, cfg, reset)
	})
}
