package datascope_test

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPersonalScopeRejectsZeroAndNontransactionalUse(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var scope datascope.PersonalScope
	for _, query := range []*gorm.DB{nil, db.Table("private_records")} {
		if scoped, err := scope.Restrict(query); scoped != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
			t.Fatalf("zero scope returned a usable query: %v, %v", scoped, err)
		}
	}
	if _, err := datascope.ResolvePersonalWrite(context.Background(), nil, 1); !errors.Is(err, datascope.ErrPersonalWriteTransactionRequired) {
		t.Fatalf("nil connection: %v", err)
	}
	if _, err := datascope.ResolvePersonalWrite(context.Background(), db, 1); !errors.Is(err, datascope.ErrPersonalWriteTransactionRequired) {
		t.Fatalf("autocommit connection: %v", err)
	}
}

func TestPersonalScopePostgres(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	exec := func(query string) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA scope_personal_runtime; SET search_path = scope_personal_runtime;
		CREATE TABLE sys_users (id bigint PRIMARY KEY, deleted_at timestamptz, enable integer NOT NULL, authority_id bigint);
		CREATE TABLE sys_authorities (authority_id bigint PRIMARY KEY, deleted_at timestamptz);
		INSERT INTO sys_users VALUES (1,NULL,1,888), (2,NULL,1,888);
		INSERT INTO sys_authorities VALUES (888,NULL);`)
	if _, err := datascope.Bootstrap(ctx, pool, "maa_datascope_test"); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO sys_tenants (id, code, name) VALUES (20, 'second', 'fixture');
		INSERT INTO sys_departments (id, tenant_id, code, name, path) VALUES (200, 20, 'root', 'fixture', '/');
		INSERT INTO sys_users (id, enable, authority_id, tenant_id, primary_department_id) VALUES (7, 1, 888, 20, 200);
		INSERT INTO sys_user_departments (tenant_id, user_id, department_id, is_primary) VALUES (20, 7, 200, true);
		UPDATE sys_authorities SET data_scope = 'all' WHERE authority_id = 888;
		CREATE TABLE private_records (id bigint PRIMARY KEY, user_id bigint, tenant_id bigint, title text);
		INSERT INTO private_records VALUES (1,7,20,'own'), (2,1,20,'peer'), (3,7,1,'wrong-tenant'), (4,7,NULL,'unknown');`)
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	begin := func(t *testing.T) *gorm.DB {
		t.Helper()
		tx := orm.WithContext(ctx).Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		t.Cleanup(func() { tx.Rollback() })
		return tx
	}
	t.Run("self scope survives prepared wrappers but cannot leave its transaction", func(t *testing.T) {
		if _, err := datascope.ResolvePersonalWrite(ctx, orm, 7); !errors.Is(err, datascope.ErrPersonalWriteTransactionRequired) {
			t.Fatalf("PostgreSQL autocommit accepted: %v", err)
		}
		tx := begin(t)
		var firstPID int
		if err := tx.Raw("SELECT pg_backend_pid()").Scan(&firstPID).Error; err != nil {
			t.Fatal(err)
		}
		scope, err := datascope.ResolvePersonalWrite(ctx, tx, 7)
		if err != nil || scope.UserID() != 7 || scope.TenantID() != 20 || scope.PrimaryDepartmentID() != 200 {
			t.Fatalf("verified actor: %+v, %v", scope, err)
		}
		for _, query := range []*gorm.DB{tx, tx.Session(&gorm.Session{PrepareStmt: true})} {
			owned, err := scope.Restrict(query.Table("private_records AS owned").Where("title IN ?", []string{"own", "peer", "wrong-tenant", "unknown"}))
			if err != nil {
				t.Fatal(err)
			}
			var ids []int64
			if err := owned.Order("id").Pluck("id", &ids).Error; err != nil || len(ids) != 1 || ids[0] != 1 {
				t.Fatalf("administrator role widened self scope: %v, %v", ids, err)
			}
		}
		preparedScope, err := datascope.ResolvePersonalWrite(ctx, tx.Session(&gorm.Session{PrepareStmt: true}), 7)
		if err != nil {
			t.Fatal(err)
		}
		if query, err := preparedScope.Restrict(tx.Table("private_records")); err != nil || query == nil {
			t.Fatalf("prepared scope could not use its plain transaction: %v", err)
		}
		owned, err := scope.Restrict(tx.Table("private_records").Where("id = ?", 2))
		if err != nil {
			t.Fatal(err)
		}
		if updated := owned.Update("title", "forbidden"); updated.Error != nil || updated.RowsAffected != 0 {
			t.Fatalf("peer update: %d, %v", updated.RowsAffected, updated.Error)
		}
		if query, err := scope.Restrict(orm.Table("private_records")); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
			t.Fatalf("scope escaped into autocommit: %v, %v", query, err)
		}
		if err := tx.Rollback().Error; err != nil {
			t.Fatal(err)
		}
		stale, err := scope.Restrict(tx.Table("private_records"))
		if err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := stale.Count(&count).Error; !errors.Is(err, sql.ErrTxDone) {
			t.Fatalf("ended transaction remained usable: %v", err)
		}
		next := begin(t)
		var nextPID int
		if err := next.Raw("SELECT pg_backend_pid()").Scan(&nextPID).Error; err != nil || nextPID != firstPID {
			t.Fatalf("transaction fixture changed backends: %d -> %d, %v", firstPID, nextPID, err)
		}
		if query, err := scope.Restrict(next.Table("private_records")); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
			t.Fatalf("scope reused on the same backend's next transaction: %v, %v", query, err)
		}
	})

	t.Run("invalid identity and organization never produce a usable scope", func(t *testing.T) {
		oversizedID := uint64(math.MaxInt64) + 1
		invalidUsers := []uint{0, 999}
		if uint64(^uint(0)) > math.MaxInt64 {
			invalidUsers = append(invalidUsers, uint(oversizedID))
		}
		for _, userID := range invalidUsers {
			tx := orm.WithContext(ctx).Begin()
			scope, err := datascope.ResolvePersonalWrite(ctx, tx, userID)
			if !errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
				t.Fatalf("invalid user %d: %v", userID, err)
			}
			if query, err := scope.Restrict(tx.Table("private_records")); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
				t.Fatalf("failed resolution issued a scope: %v, %v", query, err)
			}
			tx.Rollback()
		}
		for _, mutation := range []string{
			"UPDATE sys_users SET enable = 2 WHERE id = 7",
			"UPDATE sys_users SET deleted_at = CURRENT_TIMESTAMP WHERE id = 7",
			"UPDATE sys_tenants SET status = 'disabled' WHERE id = 20",
			"UPDATE sys_departments SET status = 'disabled' WHERE id = 200",
			"DELETE FROM sys_user_departments WHERE user_id = 7",
			"UPDATE sys_user_departments SET is_primary = false WHERE user_id = 7",
			`DROP INDEX uq_sys_user_departments_primary;
			 INSERT INTO sys_departments (id, tenant_id, parent_id, code, name, path) VALUES (201,20,200,'child','fixture','/200/');
			 INSERT INTO sys_user_departments (tenant_id,user_id,department_id,is_primary) VALUES (20,7,201,true)`,
			`SET LOCAL session_replication_role = 'replica'`,
		} {
			tx := orm.WithContext(ctx).Begin()
			if err := tx.Exec(mutation).Error; err != nil {
				t.Fatal(err)
			}
			_, err := datascope.ResolvePersonalWrite(ctx, tx, 7)
			if !errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
				t.Errorf("unverified organization accepted after %s: %v", mutation, err)
			}
			tx.Rollback()
		}
	})

	t.Run("query errors and RLS never produce an empty successful scope", func(t *testing.T) {
		for _, setup := range []string{
			"ALTER TABLE sys_users RENAME COLUMN primary_department_id TO unavailable_department",
			`CREATE ROLE maa_personal_scope_reader NOLOGIN;
			 GRANT USAGE ON SCHEMA scope_personal_runtime TO maa_personal_scope_reader;
			 GRANT SELECT, UPDATE ON sys_users,sys_tenants,sys_departments,sys_user_departments TO maa_personal_scope_reader;
			 ALTER TABLE sys_user_departments ENABLE ROW LEVEL SECURITY;
			 CREATE POLICY personal_scope_fixture ON sys_user_departments USING (false);
			 SET LOCAL ROLE maa_personal_scope_reader`,
		} {
			tx := orm.WithContext(ctx).Begin()
			if err := tx.Exec(setup).Error; err != nil {
				t.Fatal(err)
			}
			scope, err := datascope.ResolvePersonalWrite(ctx, tx, 7)
			if err == nil || errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
				t.Errorf("database error was swallowed: %v", err)
			}
			if query, err := scope.Restrict(tx.Table("private_records")); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
				t.Errorf("query error issued a usable scope: %v, %v", query, err)
			}
			tx.Rollback()
		}
	})

	t.Run("personal reads use a verified read-only snapshot", func(t *testing.T) {
		verifyPersonalRead(t, ctx, orm, cfg)
	})

	t.Run("ownership rows remain locked until the caller ends the transaction", func(t *testing.T) {
		tx := begin(t)
		if _, err := datascope.ResolvePersonalWrite(ctx, tx, 7); err != nil {
			t.Fatal(err)
		}
		other := stdlib.OpenDB(*cfg)
		defer other.Close()
		for _, query := range []string{
			"SELECT id FROM sys_users WHERE id = 7 FOR UPDATE NOWAIT",
			"SELECT id FROM sys_tenants WHERE id = 20 FOR UPDATE NOWAIT",
			"SELECT id FROM sys_departments WHERE id = 200 FOR UPDATE NOWAIT",
			"SELECT user_id FROM sys_user_departments WHERE user_id = 7 FOR UPDATE NOWAIT",
		} {
			competing, err := other.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := competing.ExecContext(ctx, "SET LOCAL search_path = scope_personal_runtime"); err != nil {
				t.Fatal(err)
			}
			_, err = competing.ExecContext(ctx, query)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
				t.Errorf("ownership lock was not retained for %s: %v", query, err)
			}
			competing.Rollback()
		}
		if err := tx.Rollback().Error; err != nil {
			t.Fatal(err)
		}
		if _, err := other.ExecContext(ctx, "UPDATE scope_personal_runtime.sys_users SET enable = 2 WHERE id = 7"); err != nil {
			t.Fatal(err)
		}
		next := begin(t)
		if _, err := datascope.ResolvePersonalWrite(ctx, next, 7); !errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
			t.Fatalf("new transaction ignored revoked membership: %v", err)
		}
	})
}
