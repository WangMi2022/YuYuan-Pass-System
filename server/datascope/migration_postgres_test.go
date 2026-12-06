package datascope

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"
)

// Requires an explicitly isolated, disposable PostgreSQL database. Never points
// at the application configuration or creates fixtures in an existing schema.
func TestOrganizationMigrationPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("set MAA_DATASCOPE_TEST_DSN for the disposable maa_datascope_test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal("open isolated PostgreSQL fixture")
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	var name string
	if err := db.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name); err != nil || name != "maa_datascope_test" {
		t.Fatal("requires a PostgreSQL database named maa_datascope_test")
	}
	fixture := func(t *testing.T, schema string, statements string) {
		t.Helper()
		for _, query := range []string{
			`CREATE SCHEMA ` + schema,
			`SET search_path = ` + schema,
			`CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL);
			 CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
			 INSERT INTO sys_users VALUES (1,NULL,1),(2,NULL,2),(3,CURRENT_TIMESTAMP,1);
			 INSERT INTO sys_authorities VALUES (888,NULL),(889,NULL);`, statements,
		} {
			if query != "" {
				if _, err := db.ExecContext(ctx, query); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	plan := func(t *testing.T) Report {
		t.Helper()
		state, err := Inspect(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	apply := func(t *testing.T) BootstrapResult {
		t.Helper()
		result, err := Bootstrap(ctx, db, "maa_datascope_test")
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	t.Run("old database is read-only until intentional bootstrap", func(t *testing.T) {
		fixture(t, "scope_legacy", "")
		before := plan(t)
		if before.Schema != "unprepared" || before.Users.Unassigned != 2 || before.Roles.Unconfigured != 2 || !before.CanBootstrap {
			t.Fatalf("unexpected preflight: %+v", before)
		}
		if _, err := Bootstrap(ctx, db, "different_database"); !errors.Is(err, ErrDatabaseMismatch) {
			t.Fatalf("database mismatch: %v", err)
		}
		if state := plan(t); state.Schema != "unprepared" {
			t.Fatalf("preflight or mismatch modified the legacy schema: %+v", state)
		}
		first := apply(t)
		if first.UsersAssigned != 2 || first.PrimaryMembershipsChanged != 2 || first.Report.Users.Unassigned != 0 || first.Report.Roles.Unconfigured != 2 {
			t.Fatalf("unexpected organization assignments: %+v", first)
		}
		if first.Report.Organization.Tenants != 1 || first.Report.Organization.Departments != 1 || first.Report.Organization.Memberships != 2 {
			t.Fatalf("wrong organization totals: %+v", first.Report.Organization)
		}
		var deletedMapped bool
		if err := db.QueryRowContext(ctx, `SELECT tenant_id IS NOT NULL FROM sys_users WHERE id=3`).Scan(&deletedMapped); err != nil || deletedMapped {
			t.Fatal("soft-deleted user changed")
		}
		second := apply(t)
		if second.UsersAssigned != 0 || second.PrimaryMembershipsChanged != 0 || second.Report.Organization != first.Report.Organization {
			t.Fatalf("repeat bootstrap changed existing assignments: %+v", second)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO sys_users (id,enable) VALUES (4,1)`); err != nil {
			t.Fatalf("old application can no longer register users: %v", err)
		}
		if plan(t).Users.Unassigned != 1 {
			t.Fatal("preflight did not detect a legacy write without ownership")
		}
	})

	t.Run("a second tenant prevents guessed ownership", func(t *testing.T) {
		fixture(t, "scope_ambiguous", "")
		apply(t)
		if _, err := db.ExecContext(ctx, `INSERT INTO sys_tenants(code,name) VALUES ('second','fixture'); INSERT INTO sys_users (id,enable) VALUES(4,1)`); err != nil {
			t.Fatal(err)
		}
		if state := plan(t); state.CanBootstrap || state.Users.Unassigned != 1 {
			t.Fatalf("unsafe preflight allowed: %+v", state)
		}
		if _, err := Bootstrap(ctx, db, "maa_datascope_test"); !errors.Is(err, ErrUnsafeBootstrap) {
			t.Fatalf("multiple-tenant bootstrap was not refused: %v", err)
		}
		if plan(t).Users.Unassigned != 1 {
			t.Fatal("bootstrap assigned an ambiguous user")
		}
	})

	t.Run("database fences cross-tenant membership and authority levels", func(t *testing.T) {
		fixture(t, "scope_constraints", "")
		apply(t)
		if _, err := db.ExecContext(ctx, `INSERT INTO sys_tenants(code,name) VALUES ('second','fixture');
		    INSERT INTO sys_departments (tenant_id, code, name, path)
		    SELECT id, 'root', 'second-root', '/' FROM sys_tenants WHERE code='second'`); err != nil {
			t.Fatal(err)
		}
		for _, query := range []string{
			`INSERT INTO sys_user_departments (tenant_id,user_id,department_id)
			 SELECT tenant_id,1,id FROM sys_departments WHERE name='second-root'`,
			`UPDATE sys_authorities SET data_scope='all' WHERE authority_id=889`,
		} {
			if _, err := db.ExecContext(ctx, query); err == nil {
				t.Fatalf("inconsistent organization writes must be rejected: %s", query)
			}
		}
		if state := plan(t); state.Organization.Memberships != 2 || state.Roles.Unconfigured != 2 {
			t.Fatalf("rejected writes changed the data: %+v", state)
		}
	})

	t.Run("partial schema is not adopted", func(t *testing.T) {
		fixture(t, "scope_partial", `ALTER TABLE sys_users ADD COLUMN tenant_id bigint`)
		if state := plan(t); state.Schema != "partial" || state.CanBootstrap {
			t.Fatalf("unexpected partial state: %+v", state)
		}
		if _, err := Bootstrap(ctx, db, "maa_datascope_test"); !errors.Is(err, ErrUnsafeBootstrap) {
			t.Fatalf("partial schema was not refused: %v", err)
		}
	})

	t.Run("failed assignment rolls the additive schema back", func(t *testing.T) {
		fixture(t, "scope_rollback", `CREATE FUNCTION refuse_scope_fixture_update() RETURNS trigger LANGUAGE plpgsql AS $$
		  BEGIN RAISE EXCEPTION 'synthetic migration rejection'; END; $$;
		CREATE TRIGGER refuse_scope_fixture_update BEFORE UPDATE ON sys_users FOR EACH ROW EXECUTE FUNCTION refuse_scope_fixture_update()`)
		if _, err := Bootstrap(ctx, db, "maa_datascope_test"); err == nil {
			t.Fatal("synthetic write should fail")
		}
		if state := plan(t); state.Schema != "unprepared" || state.Users.Unassigned != 2 {
			t.Fatalf("failed bootstrap left a partial migration: %+v", state)
		}
	})
}
