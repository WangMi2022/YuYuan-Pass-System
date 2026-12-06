package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"github.com/jackc/pgx/v5/pgconn"
)

func verifyLegacyImportTransactions(t *testing.T, ctx context.Context, pool *sql.DB) {
	t.Helper()
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
	exec := func(query string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a later insert failure reports no imported rows", func(t *testing.T) {
		exec(`DELETE FROM work_schedule_notifications; DELETE FROM work_schedules;
			ALTER TABLE work_schedules ADD CONSTRAINT fixture_import_reject_title CHECK (title <> 'rejected import row')`)
		defer exec("ALTER TABLE work_schedules DROP CONSTRAINT fixture_import_reject_title")
		first := scheduleRequest.WorkScheduleUpsert{ClientKey: "import-a", Title: "accepted import row", Date: "2030-01-05", Time: "09:00", Type: "task"}
		second := first
		second.ClientKey, second.Title = "import-b", "rejected import row"
		count, err := WorkSchedule.ImportLegacy(ctx, 7, scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{first, second}})
		var pgErr *pgconn.PgError
		if count != 0 || !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Errorf("rolled-back import: created=%d error=%v; want zero and the insert failure", count, err)
		}
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 0 {
			t.Fatalf("failed batch left visible schedules: %+v, %v", rows, err)
		}
	})

	t.Run("a deferred commit failure reports zero and the batch can retry", func(t *testing.T) {
		exec(`DELETE FROM work_schedule_notifications; DELETE FROM work_schedules;
			CREATE TABLE fixture_import_keys (client_key varchar(128) PRIMARY KEY);
			INSERT INTO fixture_import_keys VALUES ('import-a');
			ALTER TABLE work_schedules ADD CONSTRAINT fixture_import_deferred_key
			FOREIGN KEY (client_key) REFERENCES fixture_import_keys(client_key) DEFERRABLE INITIALLY DEFERRED`)
		defer exec("ALTER TABLE work_schedules DROP CONSTRAINT fixture_import_deferred_key; DROP TABLE fixture_import_keys")
		first := scheduleRequest.WorkScheduleUpsert{ClientKey: "import-a", Title: "first deferred row", Date: "2030-01-05", Time: "09:00", Type: "task"}
		second := first
		second.ClientKey, second.Title = "import-b", "second deferred row"
		payload := scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{first, second}}
		count, err := WorkSchedule.ImportLegacy(ctx, 7, payload)
		var pgErr *pgconn.PgError
		if count != 0 || !errors.As(err, &pgErr) || pgErr.Code != "23503" {
			t.Errorf("failed import commit: created=%d error=%v; want zero and the deferred foreign-key failure", count, err)
		}
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 0 {
			t.Fatalf("failed commit left visible schedules: %+v, %v", rows, err)
		}
		exec("INSERT INTO fixture_import_keys VALUES ('import-b')")
		if count, err := WorkSchedule.ImportLegacy(ctx, 7, payload); err != nil || count != 2 {
			t.Fatalf("retry after commit failure: created=%d error=%v; want two", count, err)
		}
		if count, err := WorkSchedule.ImportLegacy(ctx, 7, payload); err != nil || count != 0 {
			t.Fatalf("retry after successful import: created=%d error=%v; want zero", count, err)
		}
		if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 2 {
			t.Fatalf("committed import is not visible exactly once: %+v, %v", rows, err)
		}
	})
}
