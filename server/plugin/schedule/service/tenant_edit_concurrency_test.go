package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"
)

func verifyTenantCalendarEditConcurrency(t *testing.T, ctx context.Context, pool *sql.DB, cfg *pgx.ConnConfig, reset func(*testing.T)) {
	t.Helper()
	otherCfg := cfg.Copy()
	otherCfg.RuntimeParams["search_path"] = "scope_schedule_tenant_edit"
	other := stdlib.OpenDB(*otherCfg)
	other.SetMaxOpenConns(4)
	defer other.Close()

	type outcome struct {
		row scheduleResponse.WorkSchedule
		err error
	}
	type operation struct {
		done   chan struct{}
		cancel context.CancelFunc
		result outcome
	}
	launch := func(t *testing.T, call func(context.Context) outcome) *operation {
		t.Helper()
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		op := &operation{done: make(chan struct{}), cancel: cancel}
		go func() {
			op.result = call(callCtx)
			close(op.done)
		}()
		// Cancellation releases a PostgreSQL wait even if a failed assertion
		// reaches cleanup before the competing transaction has been rolled back.
		t.Cleanup(func() {
			cancel()
			<-op.done
		})
		return op
	}
	await := func(op *operation) outcome {
		<-op.done
		return op.result
	}
	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if _, err := other.ExecContext(queryCtx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	begin := func(t *testing.T, query string, args ...any) (*sql.Tx, int) {
		t.Helper()
		txCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		t.Cleanup(cancel)
		tx, err := other.BeginTx(txCtx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		var pid int
		if err := tx.QueryRowContext(txCtx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(txCtx, query, args...); err != nil {
			t.Fatal(err)
		}
		return tx, pid
	}
	editorPID := func(t *testing.T) int {
		t.Helper()
		var pid int
		if err := pool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	waitBlocked := func(t *testing.T, waiter, blocker int, watched ...*operation) {
		t.Helper()
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		ticks := time.NewTicker(10 * time.Millisecond)
		defer ticks.Stop()
		for {
			var waiting bool
			if err := other.QueryRowContext(waitCtx, "SELECT $1 = ANY(pg_blocking_pids($2))", blocker, waiter).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				return
			}
			for _, op := range watched {
				select {
				case <-op.done:
					t.Fatalf("operation completed before the expected lock wait: %+v", op.result)
				default:
				}
			}
			select {
			case <-waitCtx.Done():
				t.Fatalf("backend %d did not wait for backend %d: %v", waiter, blocker, waitCtx.Err())
			case <-ticks.C:
			}
		}
	}
	edit := func(t *testing.T, id uint, remove bool) *operation {
		t.Helper()
		return launch(t, func(callCtx context.Context) outcome {
			if remove {
				return outcome{err: WorkSchedule.Delete(callCtx, 7, id)}
			}
			row, err := WorkSchedule.Update(callCtx, 7, tenantEditPayload(id))
			return outcome{row: row, err: err}
		})
	}
	assertCalendar := func(t *testing.T, user, id uint, title string, present bool) {
		t.Helper()
		rows, err := WorkSchedule.List(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == id {
				if !present || row.Title != title {
					t.Fatalf("calendar user=%d schedule=%d: %+v; want present=%t title=%q", user, id, row, present, title)
				}
				return
			}
		}
		if present {
			t.Fatalf("calendar user=%d is missing schedule %d", user, id)
		}
	}

	const newReminder = `INSERT INTO work_schedule_notifications
		(id,user_id,tenant_id,schedule_id,title,occurrence_at)
		VALUES(200,7,20,10,'concurrent reminder','2030-01-05 12:00:00+00')`
	for _, action := range []struct {
		name   string
		remove bool
	}{{name: "update"}, {name: "delete", remove: true}} {
		t.Run(action.name+" clears a worker reminder committed while waiting for the parent", func(t *testing.T) {
			reset(t)
			pid := editorPID(t)
			worker, workerPID := begin(t, "SELECT id FROM work_schedules WHERE id=10 FOR SHARE")
			editor := edit(t, 10, action.remove)
			waitBlocked(t, pid, workerPID, editor)
			// SHARE does not alter the parent tuple. RR would keep its earlier
			// child snapshot and silently miss this newly committed occurrence.
			if _, err := worker.ExecContext(ctx, newReminder); err != nil {
				t.Fatal(err)
			}
			if err := worker.Commit(); err != nil {
				t.Fatal(err)
			}
			result := await(editor)
			if result.err != nil || (!action.remove && (result.row.ID != 10 || result.row.Title != "changed")) {
				t.Fatalf("calendar edit after worker commit: %+v", result)
			}
			assertCalendar(t, 7, 10, "changed", !action.remove)
			if action.remove {
				// Restore only the parent fixture so an orphaned reminder cannot
				// hide behind the normal inbox exclusion of deleted parents.
				exec(t, "UPDATE work_schedules SET deleted_at=NULL WHERE id=10")
			}
			assertScheduleInbox(t, 7, 12, 1, 108)
			if err := WorkSchedule.MarkNotificationRead(ctx, 7, 200); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("worker reminder survived the edit: %v", err)
			}
		})
		for _, reassignment := range []struct {
			name         string
			user, tenant uint
		}{{name: "same tenant new owner", user: 8, tenant: 20}, {name: "new tenant and owner", user: 1, tenant: 1}} {
			t.Run(action.name+" rejects a parent reassigned to "+reassignment.name+" during the wait", func(t *testing.T) {
				reset(t)
				// Parent 16 has no references after removing this fixture row,
				// so the competing reassignment preserves the real foreign keys.
				exec(t, "DELETE FROM work_schedule_notifications WHERE id=108")
				pid := editorPID(t)
				owner, ownerPID := begin(t, "UPDATE work_schedules SET user_id=$1,tenant_id=$2 WHERE id=16", reassignment.user, reassignment.tenant)
				editor := edit(t, 16, action.remove)
				waitBlocked(t, pid, ownerPID, editor)
				if err := owner.Commit(); err != nil {
					t.Fatal(err)
				}
				result := await(editor)
				if !errors.Is(result.err, gorm.ErrRecordNotFound) || result.row.ID != 0 {
					t.Fatalf("edit accepted the reassigned parent: %+v", result)
				}
				assertCalendar(t, 7, 16, "", false)
				assertCalendar(t, reassignment.user, 16, "original-16", true)
				assertScheduleInbox(t, 7, 12, 1, 100)
			})
		}
	}

	t.Run("parent lock blocks new foreign key references while the editor waits on reminders", func(t *testing.T) {
		reset(t)
		pid := editorPID(t)
		blocker, blockerPID := begin(t, "SELECT id FROM work_schedule_notifications WHERE id=100 FOR UPDATE")
		editor := edit(t, 10, false)
		waitBlocked(t, pid, blockerPID, editor)
		inserter, insertPID := begin(t, "SELECT 1")
		insert := launch(t, func(callCtx context.Context) outcome {
			_, err := inserter.ExecContext(callCtx, newReminder)
			return outcome{err: err}
		})
		// FK validation needs parent KEY SHARE; observing this wait proves
		// the editor's parent lock is stronger than NO KEY UPDATE or SHARE.
		waitBlocked(t, insertPID, pid, editor, insert)
		insert.cancel()
		if result := await(insert); result.err == nil {
			t.Fatal("foreign key insertion escaped the editor's parent lock")
		}
		_ = inserter.Rollback()
		if err := blocker.Commit(); err != nil {
			t.Fatal(err)
		}
		result := await(editor)
		if result.err != nil || result.row.ID != 10 || result.row.Title != "changed" {
			t.Fatalf("editor failed after the blocked insertion was cancelled: %+v", result)
		}
		assertCalendar(t, 7, 10, "changed", true)
		assertScheduleInbox(t, 7, 12, 1, 108)
		if err := WorkSchedule.MarkNotificationRead(ctx, 7, 200); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("cancelled insertion left a reminder: %v", err)
		}
	})
}
