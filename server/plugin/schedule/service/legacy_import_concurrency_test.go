package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func verifyLegacyImportConcurrency(t *testing.T, ctx context.Context, pool *sql.DB, cfg *pgx.ConnConfig) {
	t.Helper()
	t.Setenv(scheduleTenantCalendarReadEnv, "")
	baseline, err := WorkSchedule.List(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	before := make(map[uint]bool, len(baseline))
	for _, row := range baseline {
		before[row.ID] = true
	}
	// Only batch one's second insert pauses. In the unsorted implementation,
	// batch two can already own B while waiting for batch one's A.
	if _, err := pool.ExecContext(ctx, `CREATE FUNCTION fixture_gate_legacy_import() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.client_key = 'import-concurrency-b' AND NEW.title = 'batch-one-b' THEN
				PERFORM pg_advisory_xact_lock(1296122195, 43921);
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_gate_legacy_import BEFORE INSERT ON work_schedules
		FOR EACH ROW EXECUTE FUNCTION fixture_gate_legacy_import()`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := pool.ExecContext(cleanup, `DROP TRIGGER fixture_gate_legacy_import ON work_schedules;
			DROP FUNCTION fixture_gate_legacy_import()`); err != nil {
			t.Errorf("remove import concurrency fixture: %v", err)
		}
	}()

	workerCfg := cfg.Copy()
	workerCfg.RuntimeParams["search_path"] = "scope_schedule_dual_write"
	workerCfg.RuntimeParams["application_name"] = "maa_fixture_import_workers"
	workers := stdlib.OpenDB(*workerCfg)
	workers.SetMaxOpenConns(2)
	workers.SetMaxIdleConns(2)
	defer workers.Close()
	// Warm and identify exactly the two worker sessions without changing the
	// original fixture pool's max-one connection/search_path contract.
	one, err := workers.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	two, err := workers.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	var pidOne, pidTwo int
	if err := one.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pidOne); err != nil {
		t.Fatal(err)
	}
	if err := two.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pidTwo); err != nil {
		t.Fatal(err)
	}
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}
	if err := two.Close(); err != nil {
		t.Fatal(err)
	}
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: workers}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}

	controlCfg := cfg.Copy()
	controlCfg.RuntimeParams["search_path"] = "scope_schedule_dual_write"
	controlCfg.RuntimeParams["application_name"] = "maa_fixture_import_controller"
	controls := stdlib.OpenDB(*controlCfg)
	controls.SetMaxOpenConns(1)
	defer controls.Close()
	control, err := controls.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	var controllerPID int
	if err := control.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&controllerPID); err != nil {
		t.Fatal(err)
	}
	if _, err := control.ExecContext(ctx, "SELECT pg_advisory_lock(1296122195, 43921)"); err != nil {
		t.Fatal(err)
	}
	gateHeld := true
	releaseGate := func(releaseCtx context.Context) error {
		if !gateHeld {
			return nil
		}
		var released bool
		if err := control.QueryRowContext(releaseCtx, "SELECT pg_advisory_unlock(1296122195, 43921)").Scan(&released); err != nil {
			return err
		}
		if !released {
			t.Error("import fixture controller did not own the gate")
		}
		gateHeld = false
		return nil
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := releaseGate(cleanup); err != nil {
			t.Errorf("release import fixture gate: %v", err)
		}
	}()

	previous := global.MAA_DB
	global.MAA_DB = orm
	defer func() { global.MAA_DB = previous }()
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	type outcome struct {
		created int
		err     error
	}
	var first, second outcome
	firstDone, secondDone := make(chan struct{}), make(chan struct{})
	secondStarted := false
	defer func() {
		cancel()
		cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if err := releaseGate(cleanup); err != nil {
			t.Errorf("unblock import workers during cleanup: %v", err)
		}
		<-firstDone
		if secondStarted {
			<-secondDone
		}
	}()
	entry := func(key, title string) scheduleRequest.WorkScheduleUpsert {
		return scheduleRequest.WorkScheduleUpsert{ClientKey: key, Title: title, Date: "2030-01-05", Time: "09:00", Type: "task"}
	}
	batchOne := scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{
		entry("import-concurrency-a", "batch-one-a"), entry("import-concurrency-b", "batch-one-b"),
	}}
	batchTwo := scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{
		entry("import-concurrency-b", "batch-two-b"), entry("import-concurrency-a", "batch-two-a"),
	}}
	go func() {
		first.created, first.err = WorkSchedule.ImportLegacy(runCtx, 7, batchOne)
		close(firstDone)
	}()

	waitCtx, stopWait := context.WithTimeout(runCtx, 2*time.Second)
	defer stopWait()
	ticks := time.NewTicker(10 * time.Millisecond)
	defer ticks.Stop()
	var firstPID int
	for firstPID == 0 {
		if err := control.QueryRowContext(waitCtx, `SELECT CASE
			WHEN $1 = ANY(pg_blocking_pids($2)) THEN $2
			WHEN $1 = ANY(pg_blocking_pids($3)) THEN $3 ELSE 0 END`, controllerPID, pidOne, pidTwo).Scan(&firstPID); err != nil {
			t.Fatal(err)
		}
		if firstPID != 0 {
			break
		}
		select {
		case <-firstDone:
			t.Fatalf("first import finished before its second-insert gate: %+v", first)
		case <-waitCtx.Done():
			t.Fatal("first import never waited for the controlled gate")
		case <-ticks.C:
		}
	}
	secondPID := pidOne
	if firstPID == pidOne {
		secondPID = pidTwo
	}
	secondStarted = true
	go func() {
		second.created, second.err = WorkSchedule.ImportLegacy(runCtx, 7, batchTwo)
		close(secondDone)
	}()
	for {
		var blocked bool
		if err := control.QueryRowContext(waitCtx, "SELECT $1 = ANY(pg_blocking_pids($2))", firstPID, secondPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case <-firstDone:
			t.Fatalf("first import escaped its gate: %+v", first)
		case <-secondDone:
			t.Fatalf("second import finished before waiting on the first: %+v", second)
		case <-waitCtx.Done():
			t.Fatal("second import never waited for the first import")
		case <-ticks.C:
		}
	}
	if err := releaseGate(runCtx); err != nil {
		t.Fatal(err)
	}
	for _, done := range []<-chan struct{}{firstDone, secondDone} {
		select {
		case <-done:
		case <-runCtx.Done():
			t.Fatal("overlapping reverse imports did not complete")
		}
	}
	if first.err != nil || second.err != nil || first.created+second.created != 2 {
		t.Fatalf("overlapping reverse imports: first created=%d err=%v; second created=%d err=%v; want both committed with two total inserts", first.created, first.err, second.created, second.err)
	}
	rows, err := WorkSchedule.List(runCtx, 7)
	if err != nil || len(rows) != len(baseline)+2 {
		t.Fatalf("calendar after concurrent imports: %+v, %v", rows, err)
	}
	found := make(map[string]bool)
	for _, row := range rows {
		if !before[row.ID] {
			found[row.Title] = true
		}
	}
	if len(found) != 2 || !found["batch-one-a"] || !found["batch-one-b"] {
		t.Fatalf("concurrent retries changed the winning browser entries: %+v", found)
	}
	if count, err := WorkSchedule.ImportLegacy(runCtx, 7, batchTwo); err != nil || count != 0 {
		t.Fatalf("committed overlap was not idempotent: created=%d err=%v", count, err)
	}
}
