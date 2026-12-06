package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"
)

func verifyTenantReminderRecheck(t *testing.T, ctx context.Context, pool *sql.DB, cfg *pgx.ConnConfig) {
	t.Helper()
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "true")
	otherCfg := cfg.Copy()
	otherCfg.RuntimeParams["search_path"] = "scope_schedule_dual_write"
	other := stdlib.OpenDB(*otherCfg)
	other.SetMaxOpenConns(3)
	defer other.Close()
	now := time.Date(2030, 1, 5, 10, 0, 0, 0, time.Local)
	type outcome struct {
		rows []model.WorkScheduleNotification
		err  error
	}
	scanWhileEdited := func(t *testing.T, mutation string) outcome {
		t.Helper()
		if _, err := pool.ExecContext(ctx, `DELETE FROM work_schedule_notifications; DELETE FROM work_schedules;
			INSERT INTO work_schedules(id,user_id,tenant_id,client_key,title,note,schedule_date,schedule_time,type,recurrence_enabled,recurrence_mode)
			VALUES(10,7,20,'recheck','before','old note','2030-01-05','09:00','task',true,'daily')`); err != nil {
			t.Fatal(err)
		}
		var workerPID int
		if err := pool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&workerPID); err != nil {
			t.Fatal(err)
		}
		editorCtx, stopEditor := context.WithTimeout(ctx, 6*time.Second)
		defer stopEditor()
		editor, err := other.BeginTx(editorCtx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer editor.Rollback()
		var editorPID int
		if err := editor.QueryRowContext(editorCtx, "SELECT pg_backend_pid()").Scan(&editorPID); err != nil {
			t.Fatal(err)
		}
		if _, err := editor.ExecContext(editorCtx, "SELECT id FROM work_schedules WHERE id=10 FOR UPDATE"); err != nil {
			t.Fatal(err)
		}
		workerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		done := make(chan struct{})
		var result outcome
		go func() {
			result.rows, result.err = WorkSchedule.ScanDueNotifications(workerCtx, now)
			close(done)
		}()
		defer func() { cancel(); <-done }()
		waitCtx, stopWait := context.WithTimeout(ctx, 2*time.Second)
		defer stopWait()
		ticks := time.NewTicker(10 * time.Millisecond)
		defer ticks.Stop()
		for {
			var blocked bool
			if err := other.QueryRowContext(waitCtx, "SELECT $1 = ANY(pg_blocking_pids($2))", editorPID, workerPID).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			if blocked {
				break
			}
			select {
			case <-done:
				t.Fatalf("worker completed before its parent lock wait: %+v", result)
			case <-waitCtx.Done():
				t.Fatal("worker never waited for the edited parent")
			case <-ticks.C:
			}
		}
		// The worker has already scanned the old payload and is now waiting
		// for this parent. Change it only after that real database barrier.
		if _, err := editor.ExecContext(editorCtx, mutation); err != nil {
			t.Fatal(err)
		}
		if err := editor.Commit(); err != nil {
			t.Fatal(err)
		}
		<-done
		return result
	}

	t.Run("same-day edit refreshes content and occurrence after the lock wait", func(t *testing.T) {
		result := scanWhileEdited(t, "UPDATE work_schedules SET title='changed',note='latest note',schedule_time='09:30' WHERE id=10")
		if result.err != nil || len(result.rows) != 1 {
			t.Fatalf("refreshed scan: %+v", result)
		}
		row := result.rows[0]
		if row.ID == 0 || row.ScheduleID != 10 || row.UserID != 7 || row.Title != "changed" || row.Content != "latest note" || !row.OccurrenceAt.Equal(now.Add(-30*time.Minute)) {
			t.Fatalf("worker emitted stale schedule content or time: %+v", row)
		}
		inbox, err := WorkSchedule.Notifications(ctx, 7, 12)
		if err != nil || len(inbox.List) != 1 || inbox.UnreadCount != 1 || inbox.List[0].Title != "changed" || inbox.List[0].Content != "latest note" || !inbox.List[0].OccurrenceAt.Equal(now.Add(-30*time.Minute)) {
			t.Fatalf("persisted fresh reminder: %+v, %v", inbox, err)
		}
		if again, err := WorkSchedule.ScanDueNotifications(ctx, now); err != nil || len(again) != 0 {
			t.Fatalf("refreshed occurrence was not deduplicated: %+v, %v", again, err)
		}
	})
	for _, test := range []struct {
		name     string
		mutation string
	}{
		{"time moved beyond the scan instant", "UPDATE work_schedules SET schedule_time='11:00' WHERE id=10"},
		{"start date moved to tomorrow", "UPDATE work_schedules SET schedule_date='2030-01-06' WHERE id=10"},
		{"past schedule no longer repeats", "UPDATE work_schedules SET schedule_date='2030-01-04',recurrence_enabled=false WHERE id=10"},
		{"weekly JSON selection excludes Saturday", "UPDATE work_schedules SET recurrence_mode='weekly',recurrence_weekday=6,recurrence_weekdays='[1]' WHERE id=10"},
		{"weekly legacy selection excludes Saturday", "UPDATE work_schedules SET recurrence_mode='weekly',recurrence_weekday=1,recurrence_weekdays=NULL WHERE id=10"},
		{"monthly JSON selection excludes the fifth", "UPDATE work_schedules SET recurrence_mode='monthly',recurrence_month_day=5,recurrence_month_days='[6]' WHERE id=10"},
		{"monthly legacy selection excludes the fifth", "UPDATE work_schedules SET recurrence_mode='monthly',recurrence_month_day=6,recurrence_month_days=NULL WHERE id=10"},
		{"parent soft deleted", "UPDATE work_schedules SET deleted_at=CURRENT_TIMESTAMP WHERE id=10"},
		{"parent assigned to another owner", "UPDATE work_schedules SET user_id=1,tenant_id=1 WHERE id=10"},
		{"parent physically removed", "DELETE FROM work_schedules WHERE id=10"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := scanWhileEdited(t, test.mutation)
			if result.err != nil || len(result.rows) != 0 {
				t.Fatalf("changed parent is no longer eligible: %+v", result)
			}
			assertScheduleInbox(t, 7, 12, 0)
		})
	}
	t.Run("nullable source fields preserve fallback content and unknown tenant", func(t *testing.T) {
		result := scanWhileEdited(t, "UPDATE work_schedules SET title='unknown tenant',tenant_id=NULL,note=NULL,schedule_time='09:30',recurrence_enabled=false,recurrence_weekdays=NULL,recurrence_month_days=NULL WHERE id=10")
		if result.err != nil || len(result.rows) != 1 || result.rows[0].Title != "unknown tenant" || result.rows[0].Content != "日程已到设定时间（09:30），请及时处理。" || !result.rows[0].OccurrenceAt.Equal(now.Add(-30*time.Minute)) {
			t.Fatalf("nullable source projection: %+v", result)
		}
		// Current membership is not historical ownership. Tenant inbox hides
		// this reminder, while the legacy public inbox can still read it.
		assertScheduleInbox(t, 7, 12, 0)
		t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "")
		assertScheduleInbox(t, 7, 12, 1, result.rows[0].ID)
	})
	t.Run("prepared queries reload complete source fields", func(t *testing.T) {
		previous := global.MAA_DB
		global.MAA_DB = previous.Session(&gorm.Session{PrepareStmt: true})
		defer func() { global.MAA_DB = previous }()
		result := scanWhileEdited(t, "UPDATE work_schedules SET title='prepared current',note=NULL,schedule_time='09:45',recurrence_enabled=false WHERE id=10")
		if result.err != nil || len(result.rows) != 1 || result.rows[0].Title != "prepared current" || result.rows[0].Content != "日程已到设定时间（09:45），请及时处理。" || !result.rows[0].OccurrenceAt.Equal(now.Add(-15*time.Minute)) {
			t.Fatalf("prepared source projection: %+v", result)
		}
		assertScheduleInbox(t, 7, 12, 1, result.rows[0].ID)
	})
}
