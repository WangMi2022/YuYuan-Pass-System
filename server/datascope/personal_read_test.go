package datascope_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"
)

func verifyPersonalRead(t *testing.T, ctx context.Context, orm *gorm.DB, cfg *pgx.ConnConfig) {
	t.Helper()
	options := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	begin := func(t *testing.T, opts *sql.TxOptions) *gorm.DB {
		t.Helper()
		tx := orm.WithContext(ctx).Begin(opts)
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		t.Cleanup(func() { tx.Rollback() })
		return tx
	}
	t.Run("requires actual repeatable-read read-only transaction", func(t *testing.T) {
		for _, db := range []*gorm.DB{nil, orm} {
			if _, err := datascope.ResolvePersonalRead(ctx, db, 7); !errors.Is(err, datascope.ErrPersonalReadTransactionRequired) {
				t.Fatalf("nontransactional read scope: %v", err)
			}
		}
		for _, opts := range []*sql.TxOptions{
			{}, {Isolation: sql.LevelReadCommitted, ReadOnly: true},
			{Isolation: sql.LevelRepeatableRead}, {Isolation: sql.LevelSerializable, ReadOnly: true},
		} {
			tx := orm.WithContext(ctx).Begin(opts)
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			t.Cleanup(func() { tx.Rollback() })
			scope, err := datascope.ResolvePersonalRead(ctx, tx, 7)
			if !errors.Is(err, datascope.ErrPersonalReadTransactionRequired) {
				t.Fatalf("wrong transaction mode accepted: %+v, %v", opts, err)
			}
			if query, err := scope.Restrict(tx.Table("private_records")); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
				t.Fatalf("wrong transaction mode issued scope: %v, %v", query, err)
			}
			tx.Rollback()
		}
	})
	t.Run("select-only role and prepared queries preserve self scope", func(t *testing.T) {
		if err := orm.Exec(`CREATE ROLE maa_personal_read_only NOLOGIN;
			GRANT USAGE ON SCHEMA scope_personal_runtime TO maa_personal_read_only;
			GRANT SELECT ON ALL TABLES IN SCHEMA scope_personal_runtime TO maa_personal_read_only`).Error; err != nil {
			t.Fatal(err)
		}
		tx := begin(t, options)
		if err := tx.Exec("SET LOCAL ROLE maa_personal_read_only").Error; err != nil {
			t.Fatal(err)
		}
		scope, err := datascope.ResolvePersonalRead(ctx, tx.Session(&gorm.Session{PrepareStmt: true}), 7)
		if err != nil || scope.UserID() != 7 || scope.TenantID() != 20 || scope.PrimaryDepartmentID() != 200 {
			t.Fatalf("select-only resolution: %+v, %v", scope, err)
		}
		for _, query := range []*gorm.DB{tx, tx.Session(&gorm.Session{PrepareStmt: true})} {
			owned, err := scope.Restrict(query.Table("private_records AS owned"))
			if err != nil {
				t.Fatal(err)
			}
			var ids []int64
			if err := owned.Order("id").Pluck("id", &ids).Error; err != nil || len(ids) != 1 || ids[0] != 1 {
				t.Fatalf("read scope widened self: %v, %v", ids, err)
			}
		}
		if query, err := scope.Restrict(orm); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
			t.Fatalf("read scope escaped transaction: %v, %v", query, err)
		}
		if err := tx.Commit().Error; err != nil {
			t.Fatal(err)
		}
		next := begin(t, options)
		if query, err := scope.Restrict(next); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
			t.Fatalf("read scope reused in next transaction: %v, %v", query, err)
		}
	})
	t.Run("persistent writes and RLS filtering are errors", func(t *testing.T) {
		tx := orm.WithContext(ctx).Begin(options)
		scope, err := datascope.ResolvePersonalRead(ctx, tx, 7)
		if err != nil {
			t.Fatal(err)
		}
		query, err := scope.Restrict(tx.Table("private_records"))
		if err != nil {
			t.Fatal(err)
		}
		err = query.Update("title", "not permitted").Error
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "25006" {
			t.Errorf("persistent write was not rejected by read-only transaction: %v", err)
		}
		tx.Rollback()
		if err := orm.Exec("ALTER TABLE sys_user_departments ENABLE ROW LEVEL SECURITY").Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := orm.Exec("ALTER TABLE sys_user_departments DISABLE ROW LEVEL SECURITY").Error; err != nil {
				t.Error(err)
			}
		})
		tx = begin(t, options)
		if err := tx.Exec("SET LOCAL ROLE maa_personal_read_only").Error; err != nil {
			t.Fatal(err)
		}
		scope, err = datascope.ResolvePersonalRead(ctx, tx, 7)
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("RLS filtering appeared successful: %v", err)
		}
		if query, err := scope.Restrict(tx.Table("private_records")); query != nil || !errors.Is(err, datascope.ErrInvalidPersonalScope) {
			t.Errorf("RLS failure issued scope: %v, %v", query, err)
		}
	})
	t.Run("revocation and record changes share the original snapshot", func(t *testing.T) {
		other := stdlib.OpenDB(*cfg)
		defer other.Close()
		defer func() {
			if _, err := other.ExecContext(ctx, `UPDATE scope_personal_runtime.sys_users SET enable=1 WHERE id=7;
				UPDATE scope_personal_runtime.private_records SET title='own' WHERE id=1;
				DELETE FROM scope_personal_runtime.private_records WHERE id=5`); err != nil {
				t.Error(err)
			}
		}()
		tx := orm.WithContext(ctx).Begin(options)
		defer tx.Rollback()
		scope, err := datascope.ResolvePersonalRead(ctx, tx, 7)
		if err != nil {
			t.Fatal(err)
		}
		// The independent writer must finish while the reader remains open.
		// A short deadline makes accidental FOR SHARE locks fail deterministically.
		writerCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		writer, err := other.BeginTx(writerCtx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Rollback()
		if _, err := writer.ExecContext(writerCtx, `UPDATE scope_personal_runtime.sys_users SET enable=2 WHERE id=7;
			UPDATE scope_personal_runtime.private_records SET title='changed' WHERE id=1;
			INSERT INTO scope_personal_runtime.private_records VALUES (5,7,20,'new')`); err != nil {
			t.Fatalf("read scope blocked concurrent revocation: %v", err)
		}
		if err := writer.Commit(); err != nil {
			t.Fatal(err)
		}
		query, err := scope.Restrict(tx.Table("private_records"))
		if err != nil {
			t.Fatal(err)
		}
		var titles []string
		if err := query.Order("id").Pluck("title", &titles).Error; err != nil || len(titles) != 1 || titles[0] != "own" {
			t.Fatalf("identity and rows came from different snapshots: %v, %v", titles, err)
		}
		if err := tx.Commit().Error; err != nil {
			t.Fatal(err)
		}
		next := orm.WithContext(ctx).Begin(options)
		defer next.Rollback()
		if _, err := datascope.ResolvePersonalRead(ctx, next, 7); !errors.Is(err, datascope.ErrPersonalOwnerUnverified) {
			t.Fatalf("next snapshot ignored committed revocation: %v", err)
		}
	})
}
