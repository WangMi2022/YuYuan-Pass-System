package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"
)

func verifyTenantInboxConcurrency(t *testing.T, ctx context.Context, pool *sql.DB, cfg *pgx.ConnConfig, reset func(*testing.T)) {
	t.Helper()
	otherCfg := cfg.Copy()
	otherCfg.RuntimeParams["search_path"] = "scope_schedule_tenant_inbox"
	other := stdlib.OpenDB(*otherCfg)
	defer other.Close()
	var markerPID int
	if err := pool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&markerPID); err != nil {
		t.Fatal(err)
	}
	// Observe an actual lock wait, not elapsed sleep, before releasing the writer.
	compete := func(t *testing.T, mutation string, mark func(context.Context) error, blocked func(*testing.T)) error {
		t.Helper()
		writer, err := other.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Rollback()
		var writerPID int
		if err := writer.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&writerPID); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.ExecContext(ctx, mutation); err != nil {
			t.Fatal(err)
		}
		markerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		done := make(chan error, 1)
		go func() { done <- mark(markerCtx) }()
		collected := false
		defer func() {
			writer.Rollback()
			cancel()
			if !collected {
				<-done
			}
		}()
		waitCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		ticks := time.NewTicker(10 * time.Millisecond)
		defer ticks.Stop()
		for {
			var waiting bool
			if err := other.QueryRowContext(waitCtx, "SELECT $1 = ANY(pg_blocking_pids($2))", writerPID, markerPID).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case err := <-done:
				collected = true
				t.Fatalf("mark completed without waiting on the intended writer: %v", err)
			case <-waitCtx.Done():
				t.Fatal("mark did not reach the expected lock")
			case <-ticks.C:
			}
		}
		if blocked != nil {
			blocked(t)
		}
		if err := writer.Commit(); err != nil {
			t.Fatal(err)
		}
		err = <-done
		collected = true
		return err
	}
	requireSerialization := func(t *testing.T, err error) {
		t.Helper()
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "40001" {
			t.Fatalf("concurrent mutation was not rejected atomically: %v", err)
		}
	}
	t.Run("parent deletion after the snapshot rejects the entire mark-all", func(t *testing.T) {
		reset(t)
		err := compete(t, "UPDATE work_schedules SET deleted_at=CURRENT_TIMESTAMP WHERE id=10", func(c context.Context) error {
			return WorkSchedule.MarkAllNotificationsRead(c, 7)
		}, nil)
		requireSerialization(t, err)
		if _, err := other.ExecContext(ctx, "UPDATE work_schedules SET deleted_at=NULL WHERE id=10"); err != nil {
			t.Fatal(err)
		}
		assertScheduleInbox(t, 7, 12, 2, 101, 100)
	})
	t.Run("notification reassignment after the snapshot rejects a single mark", func(t *testing.T) {
		reset(t)
		err := compete(t, "UPDATE work_schedule_notifications SET user_id=8,schedule_id=11 WHERE id=100", func(c context.Context) error {
			return WorkSchedule.MarkNotificationRead(c, 7, 100)
		}, nil)
		requireSerialization(t, err)
		assertScheduleInbox(t, 7, 12, 1, 101)
		assertScheduleInbox(t, 8, 12, 2, 110, 100)
		if err := WorkSchedule.MarkNotificationRead(ctx, 7, 100); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("retry marked reassigned reminder: %v", err)
		}
	})
	t.Run("all parents are locked before reminders and later arrivals stay unread", func(t *testing.T) {
		reset(t)
		err := compete(t, "SELECT id FROM work_schedule_notifications WHERE id=101 FOR UPDATE", func(c context.Context) error {
			return WorkSchedule.MarkAllNotificationsRead(c, 7)
		}, func(t *testing.T) {
			for _, parent := range []int{10, 16} {
				probe, err := other.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				_, err = probe.ExecContext(ctx, "SELECT id FROM work_schedules WHERE id=$1 FOR UPDATE NOWAIT", parent)
				probe.Rollback()
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
					t.Fatalf("parent %d was not locked before notifications: %v", parent, err)
				}
			}
			if _, err := other.ExecContext(ctx, `INSERT INTO work_schedule_notifications
				(id,user_id,tenant_id,schedule_id,title,occurrence_at) VALUES(200,7,20,10,'new arrival','2030-01-05 12:00:00+00')`); err != nil {
				t.Fatal(err)
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		assertScheduleInbox(t, 7, 12, 1, 200)
	})
}
