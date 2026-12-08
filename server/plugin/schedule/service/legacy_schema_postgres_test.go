package service

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestScheduleLegacySchemaPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	for _, flag := range []string{scheduleTenantDualWriteEnv, scheduleTenantCalendarReadEnv, scheduleTenantCalendarEditEnv, scheduleTenantInboxEnv} {
		t.Setenv(flag, "false")
	}
	const schema = `"schedule legacy.schema"`
	const later = `schedule_legacy_later`
	cfg.RuntimeParams["search_path"] = schema
	cfg.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	pool := stdlib.OpenDB(*cfg)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	previous := global.MAA_DB
	global.MAA_DB = orm.Session(&gorm.Session{PrepareStmt: true})
	defer func() { global.MAA_DB = previous }()

	exec := func(t *testing.T, query string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	scalar := func(t *testing.T, query string) string {
		t.Helper()
		var value string
		if err := pool.QueryRowContext(ctx, query).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	exec(t, `CREATE SCHEMA `+schema+`; CREATE SCHEMA `+later)
	defer exec(t, `DROP SCHEMA `+schema+` CASCADE; DROP SCHEMA `+later+` CASCADE`)
	if err := orm.AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}); err != nil {
		t.Fatal(err)
	}
	reset := func(t *testing.T) {
		t.Helper()
		exec(t, `TRUNCATE `+schema+`.work_schedule_notifications, `+schema+`.work_schedules RESTART IDENTITY;
			INSERT INTO `+schema+`.work_schedules (id,user_id,client_key,title,schedule_date,schedule_time,type) VALUES
			(70,7,'mine','calendar','2030-01-05','09:00','task'),(80,8,'peer','peer','2030-01-05','09:00','task');
			INSERT INTO `+schema+`.work_schedule_notifications (id,user_id,schedule_id,occurrence_at,title) VALUES
			(700,7,70,'2030-01-04 09:00+00','own notification'),(800,8,80,'2030-01-04 09:00+00','peer notification')`)
	}
	exec(t, `SET search_path=`+schema+`,`+later)
	path := scalar(t, `SHOW search_path`)
	day := time.Date(2030, time.January, 5, 0, 0, 0, 0, time.Local)
	payload := scheduleRequest.WorkScheduleUpsert{ClientKey: "new", Title: "new schedule", Date: "2030-01-05", Time: "09:00", Type: "task"}

	t.Run("bound paths use the main relations with prepared statements", func(t *testing.T) {
		reset(t)
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 1 || rows[0].ID != 70 {
			t.Fatalf("warm calendar: %+v, %v", rows, err)
		}
		exec(t, `CREATE TEMP TABLE work_schedules (LIKE `+schema+`.work_schedules INCLUDING ALL);
			CREATE TEMP TABLE work_schedule_notifications (LIKE `+schema+`.work_schedule_notifications INCLUDING ALL);
			INSERT INTO pg_temp.work_schedules SELECT * FROM `+schema+`.work_schedules;
			INSERT INTO pg_temp.work_schedule_notifications SELECT * FROM `+schema+`.work_schedule_notifications;
			UPDATE pg_temp.work_schedules SET title='temporary calendar';
			UPDATE pg_temp.work_schedule_notifications SET title='temporary inbox'`)
		defer exec(t, `DROP TABLE pg_temp.work_schedule_notifications, pg_temp.work_schedules`)
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 1 || rows[0].Title != "calendar" {
			t.Errorf("calendar: %+v, %v", rows, err)
		}
		if rows, err := WorkSchedule.ListOccurrences(ctx, 7, day, day); err != nil || len(rows) != 1 || rows[0].Title != "calendar" {
			t.Errorf("occurrences: %+v, %v", rows, err)
		}
		if inbox, err := WorkSchedule.Notifications(ctx, 7, 12); err != nil || inbox.UnreadCount != 1 || len(inbox.List) != 1 || inbox.List[0].Title != "own notification" {
			t.Errorf("inbox: %+v, %v", inbox, err)
		}
		if err := WorkSchedule.MarkNotificationRead(ctx, 7, 700); err != nil {
			t.Error(err)
		}
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err != nil {
			t.Error(err)
		}
		if got := scalar(t, `SELECT count(*)::text FROM `+schema+`.work_schedule_notifications WHERE user_id=7 AND read_at IS NOT NULL`); got != "1" {
			t.Errorf("marked real reminders: %s", got)
		}
		retry := payload
		retry.ClientKey = "mine"
		if row, err := WorkSchedule.CreateOnce(ctx, 7, retry); err != nil || row.ID != 70 || row.Title != "calendar" {
			t.Errorf("create retry: %+v, %v", row, err)
		}
		created, err := WorkSchedule.Create(ctx, 7, payload)
		if err != nil || created.ID == 0 {
			t.Fatalf("create: %+v, %v", created, err)
		}
		imported := payload
		imported.ClientKey = "imported"
		if count, err := WorkSchedule.ImportLegacy(ctx, 7, scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{imported}}); err != nil || count != 1 {
			t.Errorf("import: %d, %v", count, err)
		}
		updated := payload
		updated.ID, updated.Title = 70, "real update"
		if row, err := WorkSchedule.Update(ctx, 7, updated); err != nil || row.Title != updated.Title {
			t.Errorf("update: %+v, %v", row, err)
		}
		if err := WorkSchedule.Delete(ctx, 7, created.ID); err != nil {
			t.Error(err)
		}
		if rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour)); err != nil || len(rows) != 3 {
			t.Errorf("worker: %+v, %v", rows, err)
		} else if rows[0].Title != "new schedule" || rows[1].Title != "real update" || rows[2].Title != "peer" {
			t.Errorf("worker scanned the wrong parents or processed them out of order: %+v", rows)
		}
		if rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour)); err != nil || len(rows) != 0 {
			t.Errorf("worker repeated an occurrence: %+v, %v", rows, err)
		}
		if got := scalar(t, `SELECT count(*)::text FROM `+schema+`.work_schedules WHERE client_key='imported' AND user_id=7`); got != "1" {
			t.Errorf("real import rows: %s", got)
		}
		if got := scalar(t, `SELECT count(*)::text FROM pg_temp.work_schedules WHERE title='temporary calendar' AND deleted_at IS NULL`); got != "2" || scalar(t, `SELECT count(*)::text FROM pg_temp.work_schedules`) != "2" {
			t.Errorf("temporary calendar changed: %s intact rows", got)
		}
		if got := scalar(t, `SELECT count(*)::text FROM pg_temp.work_schedule_notifications WHERE read_at IS NULL AND title='temporary inbox'`); got != "2" || scalar(t, `SELECT count(*)::text FROM pg_temp.work_schedule_notifications`) != "2" {
			t.Errorf("temporary inbox changed: %s intact rows", got)
		}
		if scalar(t, `SHOW search_path`) != path {
			t.Error("operation leaked its search path")
		}
	})

	t.Run("required current relations cannot fall back", func(t *testing.T) {
		reset(t)
		exec(t, `ALTER TABLE `+schema+`.work_schedule_notifications SET SCHEMA `+later+`;
			CREATE TEMP TABLE work_schedule_notifications (LIKE `+later+`.work_schedule_notifications INCLUDING ALL)`)
		defer exec(t, `DROP TABLE pg_temp.work_schedule_notifications; ALTER TABLE `+later+`.work_schedule_notifications SET SCHEMA `+schema)
		before := scalar(t, `SELECT title FROM `+schema+`.work_schedules WHERE id=70`)
		if updated, err := WorkSchedule.Update(ctx, 7, scheduleRequest.WorkScheduleUpsert{ID: 70, Title: "wrong update", Date: payload.Date, Time: payload.Time, Type: payload.Type}); err == nil || updated.ID != 0 {
			t.Errorf("update with missing child table: %+v, %v", updated, err)
		}
		if err := WorkSchedule.Delete(ctx, 7, 70); err == nil {
			t.Error("delete with missing child table succeeded")
		}
		if inbox, err := WorkSchedule.Notifications(ctx, 7, 12); err == nil || inbox.UnreadCount != 0 || len(inbox.List) != 0 {
			t.Errorf("inbox with missing child table: %+v, %v", inbox, err)
		}
		if err := WorkSchedule.MarkNotificationRead(ctx, 7, 700); err == nil {
			t.Error("mark with missing child table succeeded")
		}
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err == nil {
			t.Error("mark all with missing child table succeeded")
		}
		if rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour)); err == nil || rows != nil {
			t.Errorf("worker with missing child table: %+v, %v", rows, err)
		}
		if got := scalar(t, `SELECT title FROM `+schema+`.work_schedules WHERE id=70 AND deleted_at IS NULL`); got != before {
			t.Errorf("rejected operations changed the parent: %q", got)
		}
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) == 0 {
			t.Errorf("calendar depends only on its own table: %+v, %v", rows, err)
		}
		if scalar(t, `SHOW search_path`) != path {
			t.Error("rejected operation leaked its search path")
		}
	})

	t.Run("legacy import cannot write to subsequent schema", func(t *testing.T) {
		reset(t)
		exec(t, `ALTER TABLE `+schema+`.work_schedules SET SCHEMA `+later)
		defer exec(t, `ALTER TABLE `+later+`.work_schedules SET SCHEMA `+schema)
		newImport := payload
		newImport.ClientKey = "missing-primary-import"
		if count, err := WorkSchedule.ImportLegacy(ctx, 7, scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{newImport}}); err == nil || err.Error() != "日程数据暂不可用" || count != 0 {
			t.Errorf("import with missing main table: %d, %v", count, err)
		}
		if rows, err := WorkSchedule.List(ctx, 7); err == nil || rows != nil {
			t.Errorf("calendar with missing main table: %+v, %v", rows, err)
		}
		if got := scalar(t, `SELECT count(*)::text FROM `+later+`.work_schedules WHERE client_key='missing-primary-import'`); got != "0" {
			t.Errorf("import wrote to the secondary schema: %s rows", got)
		}
	})

	t.Run("a later reminder insert failure rolls back the batch", func(t *testing.T) {
		reset(t)
		exec(t, `ALTER TABLE `+schema+`.work_schedule_notifications ADD CONSTRAINT fixture_reject_due_peer CHECK (title <> 'peer')`)
		defer exec(t, `ALTER TABLE `+schema+`.work_schedule_notifications DROP CONSTRAINT fixture_reject_due_peer`)
		if rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour)); err == nil || rows != nil {
			t.Errorf("failed scan returned reminders: %+v, %v", rows, err)
		}
		if got := scalar(t, `SELECT count(*)::text FROM `+schema+`.work_schedule_notifications`); got != "2" {
			t.Errorf("failed scan changed the original reminder set: %s rows", got)
		}
	})

	t.Run("overlapping workers record each occurrence once", func(t *testing.T) {
		reset(t)
		// Both pool connections resolve the same configured schema independently.
		pool.SetMaxOpenConns(2)
		defer pool.SetMaxOpenConns(1)
		start := make(chan struct{})
		type scanResult struct {
			count int
			err   error
		}
		results := make(chan scanResult, 2)
		for range 2 {
			go func() {
				<-start
				rows, err := WorkSchedule.ScanDueNotifications(ctx, day.Add(10*time.Hour))
				results <- scanResult{count: len(rows), err: err}
			}()
		}
		close(start)
		total := 0
		for range 2 {
			result := <-results
			if result.err != nil {
				t.Errorf("concurrent worker: %v", result.err)
			}
			total += result.count
		}
		if total != 2 {
			t.Errorf("overlapping workers reported %d committed occurrences, want 2", total)
		}
	})
}
