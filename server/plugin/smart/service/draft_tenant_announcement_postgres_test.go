package service

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/datascope"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	smartModel "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"github.com/WangMi2022/mit-assets-admin/server/utils"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSmartDraftAnnouncementLifecyclePostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with disposable PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	const schema = "scope_draft_lifecycle"
	const authority = 870041
	cfg.RuntimeParams["search_path"] = schema
	cfg.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	previous := global.MAA_DB
	global.MAA_DB = orm
	defer func() { global.MAA_DB = previous }()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	scalar := func(query string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRowContext(ctx, query, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	t.Setenv("MAA_SMART_DRAFT_TENANT_WRITE", "true")
	t.Setenv("MAA_SMART_DRAFT_TENANT_READ", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "true")
	for _, f := range []string{"MAA_SCHEDULE_TENANT_DUAL_WRITE", "MAA_SCHEDULE_TENANT_INBOX", "MAA_SCHEDULE_TENANT_CALENDAR_EDIT"} {
		t.Setenv(f, "")
	}
	exec(`DROP SCHEMA IF EXISTS scope_draft_lifecycle CASCADE; CREATE SCHEMA scope_draft_lifecycle;
		CREATE TABLE sys_users(id bigint PRIMARY KEY,deleted_at timestamptz,enable integer NOT NULL,authority_id bigint);
		CREATE TABLE sys_authorities(authority_id bigint PRIMARY KEY,deleted_at timestamptz);
		INSERT INTO sys_users VALUES(1,NULL,1,888),(7,NULL,1,888),(8,NULL,1,888);
		INSERT INTO sys_authorities VALUES(888,NULL);
		CREATE TABLE gva_announcements_info(id bigint PRIMARY KEY,created_at timestamptz,updated_at timestamptz,deleted_at timestamptz,title text,content text,user_id bigint,attachments text,status text DEFAULT 'published',published_at timestamptz);
		CREATE TABLE gva_announcement_reads(id bigint PRIMARY KEY,user_id bigint NOT NULL,announcement_id bigint NOT NULL,deleted_at timestamptz,read_at timestamptz NOT NULL);
		CREATE UNIQUE INDEX idx_announcement_user_read ON gva_announcement_reads(user_id,announcement_id)`)
	if err := orm.AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}, &smartModel.SmartDraft{}); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.Bootstrap(ctx, pool, cfg.Database); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.ExpandSchedule(ctx, pool, cfg.Database); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.ExpandSmartDraft(ctx, pool, cfg.Database, schema); err != nil {
		t.Fatal(err)
	}
	if _, err := datascope.ExpandAnnouncement(ctx, pool, cfg.Database, schema); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO sys_tenants(id,code,name) VALUES(830,'life','fixture'),(831,'peer','fixture');
		INSERT INTO sys_departments(id,tenant_id,parent_id,code,name,path) VALUES(8300,830,NULL,'root','fixture','/'),(8310,831,NULL,'root','fixture','/');
		DELETE FROM sys_user_departments WHERE user_id IN(1,7,8);
		UPDATE sys_users SET tenant_id=830,primary_department_id=8300 WHERE id IN(7,8);
		INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(830,7,8300,true),(830,8,8300,true);
		UPDATE sys_users SET tenant_id=831,primary_department_id=8310 WHERE id=1;
		INSERT INTO sys_user_departments(tenant_id,user_id,department_id,is_primary) VALUES(831,1,8310,true);
		INSERT INTO gva_announcements_info(id,user_id,tenant_id,department_id,created_by,title,content) VALUES
		(500,8,830,8300,8,'季度复盘会','2030年3月5日 09:00 在三楼会议室召开季度复盘会，请准时参加。'),
		(501,1,831,8310,1,'other tenant','2030年3月5日 10:00 其他租户的内容。')`)
	enforcer := utils.GetCasbin()
	if enforcer == nil {
		t.Fatal("Casbin unavailable")
	}
	enforcer.EnableAutoSave(false)
	for _, role := range []int{authority, 888} {
		if added, err := enforcer.AddPolicy(strconv.Itoa(role), "/workSchedule/create", "POST"); err != nil || !added {
			t.Fatalf("fixture permission: %v %v", added, err)
		}
	}
	defer func() {
		for _, role := range []int{authority, 888} {
			_, _ = enforcer.RemovePolicy(strconv.Itoa(role), "/workSchedule/create", "POST")
		}
		_ = enforcer.InvalidateCache()
		enforcer.EnableAutoSave(true)
	}()
	// Warm the Casbin singleton before the single-connection pool is used.
	_ = permissionAllowed(authority, "/workSchedule/create", "POST")

	t.Run("create reuse refresh accept run on verified ownership", func(t *testing.T) {
		exec(`TRUNCATE smart_drafts, work_schedule_notifications, work_schedules RESTART IDENTITY`)
		created, err := Smart.AnnouncementDraft(ctx, 7, 500)
		if err != nil || created.ID == 0 {
			t.Fatalf("create: %+v, %v", created, err)
		}
		if got := scalar(`SELECT tenant_id::text FROM smart_drafts WHERE id=$1`, created.ID); got != "830" {
			t.Fatalf("draft not stamped with the verified tenant: %q", got)
		}
		if got := scalar(`SELECT payload->>'title' FROM smart_drafts WHERE id=$1`, created.ID); got != "季度复盘会" {
			t.Fatalf("extracted title: %q", got)
		}
		reused, err := Smart.AnnouncementDraft(ctx, 7, 500)
		if err != nil || reused.ID != created.ID {
			t.Fatalf("reuse returned a different draft: %+v, %v", reused, err)
		}
		// Expire the draft; the next call must refresh the same row, not add one.
		exec(`UPDATE smart_drafts SET expires_at = now() - interval '1 hour', payload = '{"title":"stale"}'::jsonb WHERE id=$1`, created.ID)
		refreshed, err := Smart.AnnouncementDraft(ctx, 7, 500)
		if err != nil || refreshed.ID != created.ID {
			t.Fatalf("refresh created a new row: %+v, %v", refreshed, err)
		}
		if got := scalar(`SELECT payload->>'title' FROM smart_drafts WHERE id=$1`, created.ID); got != "季度复盘会" {
			t.Fatalf("refresh did not re-read the source: %q", got)
		}
		if got := scalar(`SELECT count(*)::text FROM smart_drafts`); got != "1" {
			t.Fatalf("lifecycle left %s drafts, want 1", got)
		}
		accepted, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", created.ID)
		if err != nil {
			t.Fatalf("accept: %v", err)
		}
		if _, ok := accepted.(scheduleResponse.WorkSchedule); !ok {
			t.Fatalf("accept returned %T, want scheduleResponse.WorkSchedule", accepted)
		}
		if got := scalar(`SELECT status FROM smart_drafts WHERE id=$1`, created.ID); got != "accepted" {
			t.Fatalf("draft status after accept: %q", got)
		}
		if got := scalar(`SELECT count(*)::text FROM work_schedules WHERE tenant_id=830 AND user_id=7`); got != "1" {
			t.Fatalf("accept created %s tenant schedules, want 1", got)
		}
		// An accepted draft is a completed fact and is never refreshed.
		if _, err := Smart.AnnouncementDraft(ctx, 7, 500); err == nil {
			t.Fatal("accepted draft was regenerated")
		}
	})

	t.Run("other tenant source and other user draft are refused", func(t *testing.T) {
		exec(`TRUNCATE smart_drafts, work_schedule_notifications, work_schedules RESTART IDENTITY`)
		before := scalar(`SELECT count(*)::text FROM smart_drafts`)
		if _, err := Smart.AnnouncementDraft(ctx, 7, 501); !errors.Is(err, datascope.ErrAnnouncementSourceMissing) {
			t.Fatalf("cross-tenant source was readable: %v", err)
		}
		if got := scalar(`SELECT count(*)::text FROM smart_drafts`); got != before {
			t.Fatalf("rejected create changed drafts: %s -> %s", before, got)
		}
		owned, err := Smart.AnnouncementDraft(ctx, 8, 500)
		if err != nil || owned.ID == 0 {
			t.Fatalf("peer own draft: %+v, %v", owned, err)
		}
		// User 7 cannot accept user 8's draft even with the schedule permission.
		if _, err := Smart.AcceptDraft(ctx, 7, authority, "fixture", owned.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("other user's draft was accepted: %v", err)
		}
	})

	t.Run("a valid draft whose source was withdrawn is not reusable", func(t *testing.T) {
		exec(`TRUNCATE smart_drafts, work_schedule_notifications, work_schedules RESTART IDENTITY`)
		created, err := Smart.AnnouncementDraft(ctx, 7, 500)
		if err != nil || created.ID == 0 {
			t.Fatalf("create: %+v, %v", created, err)
		}
		// The source is withdrawn after the draft exists; reuse must fail closed.
		exec(`UPDATE gva_announcements_info SET status='draft' WHERE id=500`)
		if _, err := Smart.AnnouncementDraft(ctx, 7, 500); !errors.Is(err, datascope.ErrAnnouncementSourceMissing) {
			t.Fatalf("withdrawn source still allowed reuse: %v", err)
		}
		// Restoring the source makes the same draft reusable again (no new row).
		exec(`UPDATE gva_announcements_info SET status='published' WHERE id=500`)
		reused, err := Smart.AnnouncementDraft(ctx, 7, 500)
		if err != nil || reused.ID != created.ID {
			t.Fatalf("restored source reuse: %+v, %v", reused, err)
		}
	})

	t.Run("legacy flag off keeps the unscoped path untouched", func(t *testing.T) {
		t.Setenv("MAA_SMART_DRAFT_TENANT_WRITE", "")
		exec(`TRUNCATE smart_drafts RESTART IDENTITY`)
		draft, err := Smart.AnnouncementDraft(ctx, 7, 500)
		if err != nil || draft.ID == 0 {
			t.Fatalf("legacy create: %+v, %v", draft, err)
		}
	})
}
