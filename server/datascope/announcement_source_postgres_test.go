package datascope

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAnnouncementSourcePostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	const schema = "scope_announcement_source"
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Fixture: organization bootstrapped and announcements expanded, with one
	// announcement owned by the actor's tenant+department and peers that differ
	// in exactly one dimension each.
	exec(`DROP SCHEMA IF EXISTS scope_announcement_source CASCADE; CREATE SCHEMA scope_announcement_source;
		CREATE TABLE sys_users(id bigint PRIMARY KEY,deleted_at timestamptz,enable integer NOT NULL,authority_id bigint);
		CREATE TABLE sys_authorities(authority_id bigint PRIMARY KEY,deleted_at timestamptz);
		INSERT INTO sys_users VALUES(1,NULL,1,888),(7,NULL,1,888),(8,NULL,1,888);
		INSERT INTO sys_authorities VALUES(888,NULL);
		CREATE TABLE gva_announcements_info(id bigint PRIMARY KEY,user_id bigint,deleted_at timestamptz,title text,content text,status text DEFAULT 'published');
		CREATE TABLE gva_announcement_reads(id bigint PRIMARY KEY,user_id bigint NOT NULL,announcement_id bigint NOT NULL,deleted_at timestamptz,read_at timestamptz NOT NULL);
		CREATE UNIQUE INDEX idx_announcement_user_read ON gva_announcement_reads(user_id,announcement_id)`)
	if _, err := Bootstrap(ctx, pool, cfg.Database); err != nil {
		t.Fatal(err)
	}
	if _, err := ExpandAnnouncement(ctx, pool, cfg.Database, schema); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO sys_tenants(id,code,name) VALUES(720,'src','fixture'),(721,'other','fixture')`)
	exec(`INSERT INTO sys_departments(id,tenant_id,parent_id,code,name,path) VALUES(7200,720,NULL,'src-root','fixture','/')`)
	exec(`INSERT INTO sys_departments(id,tenant_id,parent_id,code,name,path) VALUES(7210,721,NULL,'other-root','fixture','/')`)
	exec(`INSERT INTO sys_departments(id,tenant_id,parent_id,code,name,path) VALUES(7201,720,7200,'src-sub','fixture','/7200/')`)
	exec(`DELETE FROM sys_user_departments WHERE user_id IN(1,7,8);
		UPDATE sys_users SET tenant_id=720,primary_department_id=7200 WHERE id IN(7,8);
		INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(720,7,7200,true),(720,8,7200,true);
		UPDATE sys_users SET tenant_id=721,primary_department_id=7210 WHERE id=1;
		INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(721,1,7210,true);
		INSERT INTO gva_announcements_info(id,user_id,tenant_id,department_id,created_by,title,content,status) VALUES
		(100,7,720,7200,7,'owned','owned body','published'),
		(101,8,720,7201,8,'other department','body','published'),
		(102,1,721,7210,1,'other tenant','body','published'),
		(103,7,720,7200,7,'still draft','body','draft'),
		(104,7,720,7200,7,'soft deleted','body','published');
		UPDATE gva_announcements_info SET deleted_at=now() WHERE id=104`)

	type outcome struct {
		source AnnouncementSource
		err    error
	}
	load := func(t *testing.T, id uint) outcome {
		t.Helper()
		tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		gtx := orm.Session(&gorm.Session{NewDB: true})
		// Bind the ORM session to this exact *sql.Tx so PersonalScope sees one backend.
		gtx.Statement.ConnPool = tx
		if err := PrepareAnnouncementSource(ctx, tx); err != nil {
			t.Fatalf("prepare: %v", err)
		}
		scope, err := ResolvePersonalRead(ctx, gtx, 7)
		if err != nil {
			t.Fatalf("scope: %v", err)
		}
		source, err := LoadAnnouncementSource(ctx, tx, scope, id)
		if err == nil {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
		return outcome{source, err}
	}

	t.Run("owned published announcement is readable with verified ownership", func(t *testing.T) {
		got := load(t, 100)
		if got.err != nil {
			t.Fatalf("owned source: %v", got.err)
		}
		s := got.source
		if s.ID != 100 || s.Title != "owned" || s.TenantID != 720 || s.DepartmentID != 7200 || s.Status != "published" {
			t.Fatalf("source projection: %+v", s)
		}
	})

	for _, tc := range []struct {
		name string
		id   uint
		want error
	}{
		{"other department", 101, ErrAnnouncementSourceMissing},
		{"other tenant", 102, ErrAnnouncementSourceMissing},
		{"not published", 103, ErrAnnouncementSourceMissing},
		{"soft deleted", 104, ErrAnnouncementSourceMissing},
		{"absent", 999, ErrAnnouncementSourceMissing},
	} {
		t.Run(tc.name+" is rejected without a fallback", func(t *testing.T) {
			got := load(t, tc.id)
			if !errors.Is(got.err, tc.want) {
				t.Fatalf("want %v, got %v (source %+v)", tc.want, got.err, got.source)
			}
			if got.source != (AnnouncementSource{}) {
				t.Fatalf("rejected read leaked a row: %+v", got.source)
			}
		})
	}

	t.Run("role 888/all cannot widen the department", func(t *testing.T) {
		exec(`UPDATE sys_authorities SET data_scope='all' WHERE authority_id=888`)
		got := load(t, 101)
		if !errors.Is(got.err, ErrAnnouncementSourceMissing) {
			t.Fatalf("platform role widened department: %+v, %v", got.source, got.err)
		}
	})

	t.Run("unexpanded schema is refused before any row is read", func(t *testing.T) {
		// Move the ownership columns out of the way in a scratch copy of the
		// contract: drop one FK so the full-expansion check fails closed.
		exec(`ALTER TABLE gva_announcements_info DROP CONSTRAINT fk_gva_announcements_tenant_department`)
		defer exec(`ALTER TABLE gva_announcements_info ADD CONSTRAINT fk_gva_announcements_tenant_department
			FOREIGN KEY (tenant_id, department_id) REFERENCES sys_departments (tenant_id, id) MATCH FULL ON DELETE RESTRICT ON UPDATE NO ACTION`)
		tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		err = PrepareAnnouncementSource(ctx, tx)
		if !errors.Is(err, ErrAnnouncementSourceUnverified) || !strings.Contains(err.Error(), "not_expanded") {
			t.Fatalf("partial expansion accepted: %v", err)
		}
	})

	t.Run("scope from a different transaction is refused", func(t *testing.T) {
		tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		gtx := orm.Session(&gorm.Session{NewDB: true})
		gtx.Statement.ConnPool = tx
		if err := PrepareAnnouncementSource(ctx, tx); err != nil {
			t.Fatal(err)
		}
		scope, err := ResolvePersonalRead(ctx, gtx, 7)
		if err != nil {
			t.Fatal(err)
		}
		// The scope's transaction already holds the pool's only connection; open
		// the foreign transaction on a second pool so the test does not deadlock.
		otherPool := stdlib.OpenDB(*cfg)
		defer otherPool.Close()
		other, err := otherPool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer other.Rollback()
		if _, err := LoadAnnouncementSource(ctx, other, scope, 100); !errors.Is(err, ErrAnnouncementSourceUnverified) {
			t.Fatalf("cross-transaction scope accepted: %v", err)
		}
	})
}
