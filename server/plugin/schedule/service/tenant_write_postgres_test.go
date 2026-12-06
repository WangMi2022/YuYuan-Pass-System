package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestScheduleTenantDualWritePostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run datascope/verify-postgres.sh with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var name string
	if err := db.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name); err != nil || name != "maa_datascope_test" {
		t.Fatal("unexpected database for schedule dual-write fixture")
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scope_schedule_dual_write;
		SET search_path = scope_schedule_dual_write;
		CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
		CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
		INSERT INTO sys_users (id, enable) VALUES (1, 1), (2, 1);`)
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: db}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := orm.WithContext(ctx).AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}); err != nil {
		t.Fatal(err)
	}
	previous := global.MAA_DB
	global.MAA_DB = orm
	t.Cleanup(func() { global.MAA_DB = previous })

	t.Run("inbox requires the recipient's active parent before tenant expansion", func(t *testing.T) {
		tx := orm.WithContext(ctx).Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		defer tx.Rollback()
		verifyScheduleInbox(t, tx)
	})

	payload := scheduleRequest.WorkScheduleUpsert{Title: "fixture", Date: "2030-01-04", Time: "09:15", Type: "task"}
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "")
	legacy, err := WorkSchedule.Create(ctx, 1, payload)
	if err != nil {
		t.Fatalf("legacy create on unexpanded schema: %v", err)
	}
	peer, err := WorkSchedule.Create(ctx, 2, payload)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := WorkSchedule.Create(ctx, 1, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := WorkSchedule.Delete(ctx, 1, archived.ID); err != nil {
		t.Fatal(err)
	}

	// Exercise the same calendar paths on the one pooled connection before
	// and after expansion, including reads inside and after Update's transaction.
	checkLegacyCalendar := func(t *testing.T, title, nextTitle string) {
		t.Helper()
		rows, err := WorkSchedule.List(ctx, 1)
		if err != nil || len(rows) != 1 || rows[0].ID != legacy.ID || rows[0].Title != title {
			t.Errorf("calendar list: want only the caller's active schedule; got %+v, error %v", rows, err)
		}
		day := time.Date(2030, time.January, 4, 0, 0, 0, 0, time.Local)
		occurrences, err := WorkSchedule.ListOccurrences(ctx, 1, day, day)
		if err != nil || len(occurrences) != 1 || occurrences[0].ID != legacy.ID || occurrences[0].Title != title || occurrences[0].Date != payload.Date || occurrences[0].Time != payload.Time {
			t.Errorf("calendar occurrences: want only the caller's active occurrence; got %+v, error %v", occurrences, err)
		}
		update := payload
		update.ID, update.Title = legacy.ID, nextTitle
		updated, err := WorkSchedule.Update(ctx, 1, update)
		if err != nil || updated.ID != legacy.ID || updated.Title != nextTitle {
			t.Errorf("calendar update: want the updated schedule; got %+v, error %v", updated, err)
		}
		for _, id := range []uint{peer.ID, archived.ID} {
			update.ID = id
			if _, err := WorkSchedule.Update(ctx, 1, update); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Errorf("calendar update accepted an unavailable schedule %d: %v", id, err)
			}
		}
	}
	calendarBackend := func(t *testing.T) int {
		t.Helper()
		var pid int
		if err := db.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	backendPID := calendarBackend(t)
	checkReminderScan := func(t *testing.T) {
		t.Helper()
		t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "true")
		tx := orm.WithContext(ctx).Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		defer tx.Rollback()
		var pid int
		if err := tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil || pid != backendPID {
			t.Fatalf("reminder scan needs the pre-expansion backend %d; got %d, error %v", backendPID, pid, err)
		}
		current := global.MAA_DB
		global.MAA_DB = tx
		defer func() { global.MAA_DB = current }()

		// These rows are rolled back after each pass. The global scan must
		// still serve both recipients, exclude unavailable dates/parents,
		// and retain its occurrence-key deduplication after tenant expansion.
		parents := []model.WorkSchedule{
			{UserID: 1, ClientKey: "scan-owner", Title: "owner due", ScheduleDate: "2030-01-03", ScheduleTime: "09:15", Type: "task"},
			{UserID: 2, ClientKey: "scan-peer", Title: "peer due", ScheduleDate: "2030-01-03", ScheduleTime: "09:15", Type: "task"},
			{UserID: 1, ClientKey: "scan-deleted", Title: "deleted", ScheduleDate: "2030-01-03", ScheduleTime: "09:15", Type: "task"},
			{UserID: 2, ClientKey: "scan-future", Title: "not due", ScheduleDate: "2030-01-03", ScheduleTime: "12:00", Type: "task"},
			{UserID: 1, ClientKey: "scan-yesterday", Title: "yesterday", ScheduleDate: "2030-01-02", ScheduleTime: "09:15", Type: "task"},
		}
		if err := tx.Create(&parents).Error; err != nil {
			t.Fatal(err)
		}
		if err := tx.Delete(&parents[2]).Error; err != nil {
			t.Fatal(err)
		}
		now := time.Date(2030, time.January, 3, 10, 0, 0, 0, time.Local)
		reminders, err := WorkSchedule.ScanDueNotifications(ctx, now)
		if err != nil || len(reminders) != 2 {
			t.Fatalf("global scan: want two due reminders; got %d, error %v", len(reminders), err)
		}
		want := map[uint]uint{parents[0].ID: 1, parents[1].ID: 2}
		for _, reminder := range reminders {
			recipient, ok := want[reminder.ScheduleID]
			if !ok || reminder.UserID != recipient || !reminder.OccurrenceAt.Equal(now.Add(-45*time.Minute)) {
				t.Fatalf("unexpected reminder recipient, parent or occurrence: %+v", reminder)
			}
			delete(want, reminder.ScheduleID)
			assertScheduleInbox(t, recipient, 12, 1, reminder.ID)
		}
		if retry, err := WorkSchedule.ScanDueNotifications(ctx, now); err != nil || len(retry) != 0 {
			t.Fatalf("retry: want no duplicate reminders; got %d, error %v", len(retry), err)
		}
	}
	if !t.Run("legacy calendar before tenant expansion", func(t *testing.T) {
		checkLegacyCalendar(t, payload.Title, "updated before expansion")
	}) {
		return
	}
	if !t.Run("global reminder scan before tenant expansion", checkReminderScan) {
		return
	}
	if !t.Run("legacy retry before tenant expansion", func(t *testing.T) {
		verifyLegacyCreateOnce(t, orm, ctx, backendPID)
	}) {
		return
	}
	if _, err := datascope.Bootstrap(ctx, db, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.ExpandSchedule(ctx, db, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	t.Run("legacy calendar after tenant expansion on the same connection", func(t *testing.T) {
		if pid := calendarBackend(t); pid != backendPID {
			t.Fatalf("calendar backend changed after expansion: %d -> %d", backendPID, pid)
		}
		checkLegacyCalendar(t, "updated before expansion", "updated after expansion")
		if pid := calendarBackend(t); pid != backendPID {
			t.Fatalf("calendar backend changed during verification: %d -> %d", backendPID, pid)
		}
	})

	t.Run("global reminder scan after tenant expansion on the same connection", func(t *testing.T) {
		checkReminderScan(t)
		if pid := calendarBackend(t); pid != backendPID {
			t.Fatalf("reminder backend changed during verification: %d -> %d", backendPID, pid)
		}
	})

	t.Run("legacy retry after tenant expansion on the same connection", func(t *testing.T) {
		verifyLegacyCreateOnce(t, orm, ctx, backendPID)
	})

	t.Run("inbox listing does not require reading the added tenant column", func(t *testing.T) {
		tx := orm.WithContext(ctx).Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		defer tx.Rollback()
		parent := model.WorkSchedule{UserID: 1, ClientKey: "column-grants-fixture", Title: "fixture", ScheduleDate: "2030-01-05", ScheduleTime: "09:00", Type: "task"}
		if err := tx.Create(&parent).Error; err != nil {
			t.Fatal(err)
		}
		n := model.WorkScheduleNotification{UserID: 1, ScheduleID: parent.ID, Title: "fixture", Content: "fixture reminder", OccurrenceAt: time.Date(2030, time.January, 5, 9, 0, 0, 0, time.UTC)}
		if err := tx.Create(&n).Error; err != nil {
			t.Fatal(err)
		}
		// Grant the legacy model's columns, but not the additive tenant column.
		if err := tx.Exec(`CREATE ROLE maa_fixture_inbox_columns NOLOGIN;
			GRANT USAGE ON SCHEMA scope_schedule_dual_write TO maa_fixture_inbox_columns;
			GRANT SELECT (id, user_id, deleted_at) ON work_schedules TO maa_fixture_inbox_columns;
			GRANT SELECT (id, created_at, updated_at, deleted_at, user_id, schedule_id, occurrence_at, title, content, read_at)
				ON work_schedule_notifications TO maa_fixture_inbox_columns;
			SET LOCAL ROLE maa_fixture_inbox_columns`).Error; err != nil {
			t.Fatal(err)
		}
		current := global.MAA_DB
		global.MAA_DB = tx
		defer func() { global.MAA_DB = current }()
		inbox, err := WorkSchedule.Notifications(ctx, 1, 12)
		if err != nil || inbox.UnreadCount != 1 || len(inbox.List) != 1 {
			t.Fatalf("legacy column grants: want one unread reminder; got count %d, list length %d, error %v", inbox.UnreadCount, len(inbox.List), err)
		}
		item := inbox.List[0]
		if item.ID != n.ID || item.ScheduleID != parent.ID || item.Title != n.Title || item.Content != n.Content || !item.OccurrenceAt.Equal(n.OccurrenceAt) || item.IsRead {
			t.Fatal("inbox did not return the expected response fields")
		}
	})

	exec(`INSERT INTO sys_tenants (id, code, name) VALUES (20, 'tenant20', 'fixture');
		INSERT INTO sys_departments (id, tenant_id, code, name, path) VALUES (200, 20, 'root', 'fixture', '/');
		INSERT INTO sys_users (id, enable, tenant_id, primary_department_id) VALUES (7, 1, 20, 200);
		INSERT INTO sys_user_departments (tenant_id, user_id, department_id, is_primary) VALUES (20, 7, 200, true);`)

	t.Run("tenant retries verify the actor and stored ownership", func(t *testing.T) {
		verifyTenantCreateOnce(t, orm, ctx)
	})

	t.Run("authenticated create writes the actor tenant instead of the default", func(t *testing.T) {
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		created, err := WorkSchedule.Create(ctx, 7, payload)
		if err != nil {
			t.Fatal(err)
		}
		var owner uint
		var tenant sql.NullInt64
		if err := db.QueryRowContext(ctx, `SELECT user_id, tenant_id FROM work_schedules WHERE id=$1`, created.ID).Scan(&owner, &tenant); err != nil {
			t.Fatal(err)
		}
		if owner != 7 || tenant != (sql.NullInt64{Int64: 20, Valid: true}) {
			t.Fatalf("stored owner = %d, tenant = %+v; want user 7 in tenant 20", owner, tenant)
		}
	})

	t.Run("an active user without a primary relationship cannot create a tenant row", func(t *testing.T) {
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		exec(`INSERT INTO sys_users (id, enable, tenant_id, primary_department_id) VALUES (8, 1, 20, 200)`)
		if _, err := WorkSchedule.Create(ctx, 8, payload); err == nil {
			t.Error("create accepted account membership without its primary relationship")
		}
		if rows, err := WorkSchedule.List(ctx, 8); err != nil || len(rows) != 0 {
			t.Fatalf("unverified account has %d new schedules, error = %v", len(rows), err)
		}
	})

	t.Run("dual writes reject partial expansion without inserting", func(t *testing.T) {
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		exec(`ALTER TABLE work_schedule_notifications DISABLE TRIGGER ALL`)
		defer exec(`ALTER TABLE work_schedule_notifications ENABLE TRIGGER ALL`)
		blocked := payload
		blocked.ClientKey = "partial-expansion-must-not-write"
		if _, err := WorkSchedule.Create(ctx, 7, blocked); err == nil {
			t.Error("create accepted a partial expansion with disabled foreign key triggers")
		}
		var count int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM work_schedules WHERE client_key=$1`, blocked.ClientKey).Scan(&count); err != nil || count != 0 {
			t.Fatalf("schedule count = %d, error = %v; want no insertion", count, err)
		}
	})

	t.Run("a concurrent constraint change times out without accepting a schedule", func(t *testing.T) {
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		other := stdlib.OpenDB(*cfg)
		defer other.Close()
		holding, err := other.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer holding.Rollback()
		// ALTER TABLE DISABLE TRIGGER takes this lock. Holding it on a
		// separate connection tests contention without sleeps or a race.
		if _, err := holding.ExecContext(ctx, `SET LOCAL search_path = scope_schedule_dual_write;
			LOCK TABLE work_schedule_notifications IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		blocked := payload
		blocked.ClientKey = "pending-notification-constraint-change"
		_, err = WorkSchedule.Create(ctx, 7, blocked)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			t.Errorf("create during constraint change = %v, want lock timeout", err)
		}
		var count int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM work_schedules WHERE client_key=$1`, blocked.ClientKey).Scan(&count); err != nil || count != 0 {
			t.Fatalf("schedule count = %d, error = %v; want no insertion", count, err)
		}
	})

	t.Run("reminders inherit only the exact parent tenant and retries stay idempotent", func(t *testing.T) {
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		fresh := payload
		fresh.Date, fresh.ClientKey = "2030-01-05", "new-server-entry"
		assigned, err := WorkSchedule.Create(ctx, 7, fresh)
		if err != nil {
			t.Fatal(err)
		}
		historical := fresh
		historical.ClientKey = "unscoped-browser-entry"
		imported := scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{historical}}
		if count, err := WorkSchedule.ImportLegacy(ctx, 7, imported); err != nil || count != 1 {
			t.Fatalf("legacy import count = %d, error = %v", count, err)
		}
		if count, err := WorkSchedule.ImportLegacy(ctx, 7, imported); err != nil || count != 0 {
			t.Fatalf("legacy import retry count = %d, error = %v", count, err)
		}
		var inherited sql.NullInt64
		var legacyID uint
		if err := db.QueryRowContext(ctx, `SELECT id, tenant_id FROM work_schedules WHERE user_id=7 AND client_key=$1`, historical.ClientKey).Scan(&legacyID, &inherited); err != nil || inherited.Valid {
			t.Fatalf("legacy origin must remain unknown: tenant = %+v, error = %v", inherited, err)
		}
		now := time.Date(2030, time.January, 5, 10, 0, 0, 0, time.Local)
		reminders, err := WorkSchedule.ScanDueNotifications(ctx, now)
		if err != nil || len(reminders) != 2 {
			t.Fatalf("reminders = %d, error = %v; want two due occurrences", len(reminders), err)
		}
		for parent, want := range map[uint]sql.NullInt64{assigned.ID: {Int64: 20, Valid: true}, legacyID: {}} {
			var stored sql.NullInt64
			var user uint
			err := db.QueryRowContext(ctx, `SELECT user_id, tenant_id FROM work_schedule_notifications WHERE schedule_id=$1`, parent).Scan(&user, &stored)
			if err != nil || user != 7 || stored != want {
				t.Errorf("parent %d: reminder user %d, tenant %+v, error %v; want user 7, tenant %+v", parent, user, stored, err, want)
			}
		}
		if retry, err := WorkSchedule.ScanDueNotifications(ctx, now); err != nil || len(retry) != 0 {
			t.Fatalf("retry produced %d reminders, error = %v", len(retry), err)
		}
	})

	t.Run("a failed later reminder rolls back the scan and returns nothing to send", func(t *testing.T) {
		t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
		first := payload
		first.Date, first.Title = "2030-01-06", "accepted fixture reminder"
		firstSchedule, err := WorkSchedule.Create(ctx, 7, first)
		if err != nil {
			t.Fatal(err)
		}
		second := first
		second.Title = "rejected fixture reminder"
		secondSchedule, err := WorkSchedule.Create(ctx, 7, second)
		if err != nil {
			t.Fatal(err)
		}
		exec(`ALTER TABLE work_schedule_notifications ADD CONSTRAINT fixture_reject_later_title CHECK (title <> 'rejected fixture reminder')`)
		defer exec(`ALTER TABLE work_schedule_notifications DROP CONSTRAINT fixture_reject_later_title`)
		now := time.Date(2030, time.January, 6, 10, 0, 0, 0, time.Local)
		reminders, err := WorkSchedule.ScanDueNotifications(ctx, now)
		var pgErr *pgconn.PgError
		if len(reminders) != 0 || !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Errorf("failed scan returned %d reminders, error = %v; want failed scan without deliveries", len(reminders), err)
		}
		var count int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM work_schedule_notifications WHERE schedule_id IN ($1, $2)`, firstSchedule.ID, secondSchedule.ID).Scan(&count); err != nil || count != 0 {
			t.Fatalf("persisted reminders = %d, error = %v; want complete rollback", count, err)
		}
	})
	t.Run("reminders recheck the current parent after waiting", func(t *testing.T) {
		verifyTenantReminderRecheck(t, ctx, db, cfg)
	})
	t.Run("legacy imports expose only successful transaction counts", func(t *testing.T) {
		verifyLegacyImportTransactions(t, ctx, db)
	})
	t.Run("overlapping reverse legacy imports commit without a lock cycle", func(t *testing.T) {
		verifyLegacyImportConcurrency(t, ctx, db, cfg)
	})
}
