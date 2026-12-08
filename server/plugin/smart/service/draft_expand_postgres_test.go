package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/model/common"
	commonRequest "github.com/WangMi2022/mit-assets-admin/server/model/common/request"
	announcementModel "github.com/WangMi2022/mit-assets-admin/server/plugin/announcement/model"
	scheduleModel "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	scheduleService "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/service"
	smartModel "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"github.com/WangMi2022/mit-assets-admin/server/utils"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSmartDraftTenantExpansionPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	cfg.StatementCacheCapacity = 512
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, flag := range []string{"MAA_SCHEDULE_TENANT_DUAL_WRITE", "MAA_SCHEDULE_TENANT_CALENDAR_READ", "MAA_SCHEDULE_TENANT_INBOX", "MAA_SCHEDULE_TENANT_CALENDAR_EDIT"} {
		t.Setenv(flag, "")
	}
	fixture := func(t *testing.T) (*gorm.DB, func()) {
		t.Helper()
		pool := stdlib.OpenDB(*cfg)
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)
		t.Cleanup(func() { _ = pool.Close() })
		var database, user string
		var backendPID int
		if err := pool.QueryRowContext(ctx, `SELECT current_database(), current_user, pg_backend_pid()`).Scan(&database, &user, &backendPID); err != nil || database != "maa_datascope_test" || user != "maa_fixture" {
			t.Fatal("unexpected database or role for smart draft fixture")
		}
		schema := "smart_draft_expand_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := pool.ExecContext(ctx, `CREATE SCHEMA `+schema+`; SET search_path = `+schema); err != nil {
			t.Fatal(err)
		}
		orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		orm = orm.WithContext(ctx)
		if err := orm.AutoMigrate(&smartModel.SmartDraft{}, &announcementModel.Info{}, &scheduleModel.WorkSchedule{}); err != nil {
			t.Fatal(err)
		}
		previous := global.MAA_DB
		global.MAA_DB = orm
		t.Cleanup(func() { global.MAA_DB = previous })
		t.Cleanup(func() {
			var current int
			if err := pool.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&current); err != nil || current != backendPID {
				t.Errorf("fixture lost the original cached backend %d: got %d, error %v", backendPID, current, err)
			}
		})
		return orm, func() {
			t.Helper()
			// This fixture constraint proves legacy inserts and updates keep the
			// added ownership value NULL without observing business data via SQL.
			if _, err := pool.ExecContext(ctx, `ALTER TABLE smart_drafts ADD COLUMN tenant_id bigint CHECK (tenant_id IS NULL);
				ALTER TABLE gva_announcements_info ADD COLUMN tenant_id bigint CHECK (tenant_id IS NULL),
				ADD COLUMN department_id bigint CHECK (department_id IS NULL)`); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkFields := func(t *testing.T, got, want smartModel.SmartDraft) {
		t.Helper()
		if got.ID != want.ID || got.UserID != want.UserID || got.DraftType != want.DraftType || got.SourceID != want.SourceID || got.Status != want.Status ||
			got.Confidence != want.Confidence || got.LastError != want.LastError || got.DeletedAt.Valid ||
			!got.CreatedAt.Equal(want.CreatedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) ||
			!reflect.DeepEqual(got.DedupKey, want.DedupKey) || !reflect.DeepEqual(got.Payload, want.Payload) ||
			(got.ExpiresAt == nil) != (want.ExpiresAt == nil) || (got.ExpiresAt != nil && !got.ExpiresAt.Equal(*want.ExpiresAt)) {
			t.Fatalf("public read lost current model fields: got %+v, want %+v", got, want)
		}
	}

	for _, mode := range []string{"list", "pagination"} {
		t.Run(mode+" preserves cached fields ownership soft deletion and ordering", func(t *testing.T) {
			orm, expand := fixture(t)
			born := time.Date(2025, time.January, 3, 9, 15, 0, 0, time.UTC)
			expires := born.Add(24 * time.Hour)
			firstKey, secondKey := "fixture-first", "fixture-second"
			first := smartModel.SmartDraft{MAA_MODEL: global.MAA_MODEL{CreatedAt: born, UpdatedAt: born.Add(time.Minute)}, UserID: 42, DedupKey: &firstKey, DraftType: smartModel.DraftTypeSchedule, SourceID: 705, Status: smartModel.DraftStatusDraft, Payload: common.JSONMap{"title": "first", "flag": true}, Confidence: 0.8123, ExpiresAt: &expires, LastError: "preserved fixture error"}
			second := first
			second.DedupKey, second.SourceID, second.Status = &secondKey, 706, smartModel.DraftStatusProcessing
			second.CreatedAt = born.Add(time.Hour)
			if mode == "pagination" {
				second.CreatedAt = born // Equal timestamps exercise the id DESC tie-breaker.
			}
			rows := []smartModel.SmartDraft{first, second,
				{MAA_MODEL: global.MAA_MODEL{CreatedAt: born.Add(2 * time.Hour)}, UserID: 42, DraftType: smartModel.DraftTypeOperation},
				{MAA_MODEL: global.MAA_MODEL{CreatedAt: born.Add(3 * time.Hour), DeletedAt: gorm.DeletedAt{Time: born, Valid: true}}, UserID: 42, DraftType: smartModel.DraftTypeSchedule},
				{MAA_MODEL: global.MAA_MODEL{CreatedAt: born.Add(4 * time.Hour)}, UserID: 43, DraftType: smartModel.DraftTypeSchedule},
			}
			if err := orm.Create(&rows).Error; err != nil {
				t.Fatal(err)
			}
			check := func() {
				t.Helper()
				if mode == "list" {
					got, err := Smart.Drafts(42, smartModel.DraftTypeSchedule)
					if err != nil || len(got) != 2 {
						t.Fatalf("public Drafts across expansion: %+v, %v", got, err)
					}
					checkFields(t, got[0], rows[1])
					checkFields(t, got[1], rows[0])
					all, err := Smart.Drafts(42, "")
					if err != nil || len(all) != 3 || all[0].ID != rows[2].ID {
						t.Fatalf("unfiltered personal drafts: %+v, %v", all, err)
					}
				} else {
					for page, index := range []int{1, 0} {
						info := commonRequest.PageInfo{Page: page + 1, PageSize: 1}
						got, total, err := Smart.DraftPage(42, smartModel.DraftTypeSchedule, &info)
						if err != nil || total != 2 || len(got) != 1 {
							t.Fatalf("public DraftPage across expansion: %+v, total %d, %v", got, total, err)
						}
						checkFields(t, got[0], rows[index])
					}
				}
				peer, err := Smart.Drafts(43, smartModel.DraftTypeSchedule)
				if err != nil || len(peer) != 1 || peer[0].ID != rows[4].ID {
					t.Fatalf("peer boundary changed: %+v, %v", peer, err)
				}
			}
			check()
			expand()
			check()
		})
	}

	t.Run("announcement create reuse and expired refresh keep the cached shape", func(t *testing.T) {
		orm, expand := fixture(t)
		announcement := announcementModel.Info{Title: "fixture announcement", Content: "请于2030年1月3日 09:15 到地点：仓库参加盘点。", Status: "published"}
		if err := orm.Create(&announcement).Error; err != nil {
			t.Fatal(err)
		}
		created, err := Smart.AnnouncementDraft(ctx, 42, announcement.ID)
		if err != nil || created.ID == 0 || created.Payload["title"] != announcement.Title || created.DedupKey == nil {
			t.Fatalf("create announcement draft: %+v, %v", created, err)
		}
		checkReuse := func() {
			t.Helper()
			reused, err := Smart.AnnouncementDraft(ctx, 42, announcement.ID)
			if err != nil || reused.ID != created.ID || reused.UserID != 42 || reused.SourceID != announcement.ID || reused.DraftType != smartModel.DraftTypeSchedule || reused.Status != smartModel.DraftStatusDraft || reused.Payload["date"] != "2030-01-03" || reused.Payload["time"] != "09:15" {
				t.Fatalf("reuse announcement draft across expansion: %+v, %v", reused, err)
			}
		}
		checkReuse()
		expand()
		checkReuse()
		expired := time.Now().Add(-time.Hour)
		if err := orm.Model(&smartModel.SmartDraft{}).Where("id = ?", created.ID).Update("expires_at", expired).Error; err != nil {
			t.Fatal(err)
		}
		if err := orm.Model(&announcementModel.Info{}).Where("id = ?", announcement.ID).Update("title", "refreshed fixture").Error; err != nil {
			t.Fatal(err)
		}
		refreshed, err := Smart.AnnouncementDraft(ctx, 42, announcement.ID)
		if err != nil || refreshed.ID != created.ID || refreshed.Payload["title"] != "refreshed fixture" || refreshed.ExpiresAt == nil || !refreshed.ExpiresAt.After(time.Now()) {
			t.Fatalf("expired refresh across expansion: %+v, %v", refreshed, err)
		}
		fresh := announcementModel.Info{Title: "after expansion", Content: announcement.Content, Status: "published"}
		if err := orm.Create(&fresh).Error; err != nil {
			t.Fatal(err)
		}
		own, err := Smart.AnnouncementDraft(ctx, 42, fresh.ID)
		if err != nil || own.ID == 0 || own.ID == created.ID || own.Payload["title"] != fresh.Title {
			t.Fatalf("fresh legacy insert after expansion: %+v, %v", own, err)
		}
		peer, err := Smart.AnnouncementDraft(ctx, 43, fresh.ID)
		if err != nil || peer.ID == own.ID || peer.UserID != 43 {
			t.Fatalf("announcement dedup must stay user-owned: %+v, %v", peer, err)
		}
		rows, err := Smart.Drafts(42, smartModel.DraftTypeSchedule)
		if err != nil || len(rows) != 2 {
			t.Fatalf("refresh created a duplicate: %+v, %v", rows, err)
		}
	})

	t.Run("announcement conflict fallback stays cached and never revives soft deletion", func(t *testing.T) {
		orm, expand := fixture(t)
		announcement := announcementModel.Info{Title: "conflicting fixture", Content: "2030年1月3日 09:15", Status: "published"}
		if err := orm.Create(&announcement).Error; err != nil {
			t.Fatal(err)
		}
		key := fmt.Sprintf("schedule:42:announcement:%d", announcement.ID)
		// Source drift is a fixture that misses the initial source lookup but
		// occupies the pre-existing global dedup key, forcing its public fallback.
		expires := time.Date(2050, time.January, 3, 9, 15, 0, 0, time.UTC)
		legacy := smartModel.SmartDraft{UserID: 42, DedupKey: &key, DraftType: smartModel.DraftTypeSchedule, SourceID: 0, Status: smartModel.DraftStatusAccepted, Payload: common.JSONMap{"title": "preserved conflict payload"}, Confidence: 0.8123, ExpiresAt: &expires, LastError: "preserved conflict error"}
		if err := orm.Create(&legacy).Error; err != nil {
			t.Fatal(err)
		}
		before, err := Smart.AnnouncementDraft(ctx, 42, announcement.ID)
		if err != nil || before.ID != legacy.ID || before.SourceID != 0 || before.Payload["title"] != "preserved conflict payload" {
			t.Fatalf("warm conflict fallback: %+v, %v", before, err)
		}
		expand()
		after, err := Smart.AnnouncementDraft(ctx, 42, announcement.ID)
		if err != nil {
			t.Fatalf("cached conflict fallback after expansion: %v", err)
		}
		checkFields(t, after, before)
		deletedKey := fmt.Sprintf("schedule:44:announcement:%d", announcement.ID)
		archived := smartModel.SmartDraft{MAA_MODEL: global.MAA_MODEL{DeletedAt: gorm.DeletedAt{Time: time.Now(), Valid: true}}, UserID: 44, DedupKey: &deletedKey, DraftType: smartModel.DraftTypeSchedule, SourceID: 0}
		if err := orm.Create(&archived).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := Smart.AnnouncementDraft(ctx, 44, announcement.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("deleted dedup row must not be revived: %v", err)
		}
		rows, err := Smart.Drafts(44, smartModel.DraftTypeSchedule)
		if err != nil || len(rows) != 0 {
			t.Fatalf("soft deleted conflict became visible: %+v, %v", rows, err)
		}
	})

	t.Run("accept reads stay cached with permissions owner scope retries and reverts", func(t *testing.T) {
		orm, expand := fixture(t)
		const authority = 870024
		enforcer := utils.GetCasbin()
		if enforcer == nil {
			t.Fatal("fixture Casbin enforcer unavailable")
		}
		enforcer.EnableAutoSave(false)
		subject := strconv.Itoa(authority)
		added, err := enforcer.AddPolicy(subject, "/workSchedule/create", "POST")
		t.Cleanup(func() {
			if added {
				if _, err := enforcer.RemovePolicy(subject, "/workSchedule/create", "POST"); err != nil {
					t.Error(err)
				}
			}
			if err := enforcer.InvalidateCache(); err != nil {
				t.Error(err)
			}
			enforcer.EnableAutoSave(true)
		})
		if err != nil || !added {
			t.Fatalf("add dedicated in-memory permission: %t, %v", added, err)
		}
		peer, err := scheduleService.WorkSchedule.Create(ctx, 43, scheduleRequest.WorkScheduleUpsert{ClientKey: "cache-shared-key", Title: "peer schedule", Date: "2030-01-03", Time: "09:15", Type: "announcement"})
		if err != nil {
			t.Fatal(err)
		}
		draft := smartModel.SmartDraft{UserID: 42, DraftType: smartModel.DraftTypeSchedule, Status: smartModel.DraftStatusDraft, Payload: common.JSONMap{"clientKey": "cache-shared-key", "title": "owner schedule", "date": "2030-01-03", "time": "09:15", "location": "west room", "todos": []string{"check labels"}, "note": "original fixture text"}}
		if err := orm.Create(&draft).Error; err != nil {
			t.Fatal(err)
		}
		denyAdministrator := func() {
			t.Helper()
			result, err := Smart.AcceptDraft(ctx, 42, 888, "fixture", draft.ID)
			if err == nil || result != nil || !strings.Contains(err.Error(), "当前角色没有创建日程的权限") {
				t.Fatalf("888 must have an actual API permission, including after expansion: %+v, %v", result, err)
			}
		}
		denyAdministrator()
		expand()
		denyAdministrator()
		if _, err := Smart.AcceptDraft(ctx, 43, authority, "fixture", draft.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("another user accepted the draft: %v", err)
		}
		result, err := Smart.AcceptDraft(ctx, 42, authority, "fixture", draft.ID)
		created, ok := result.(scheduleResponse.WorkSchedule)
		if err != nil || !ok || created.ID == 0 || created.ID == peer.ID || created.Title != "owner schedule" || created.Date != "2030-01-03" || created.Time != "09:15" || !strings.Contains(created.Note, "west room") || !strings.Contains(created.Note, "check labels") {
			t.Fatalf("public accept after expansion: %+v, %v", result, err)
		}
		if _, err := Smart.AcceptDraft(ctx, 42, authority, "fixture", draft.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("accepted draft was processed twice: %v", err)
		}
		retry := smartModel.SmartDraft{UserID: 42, DraftType: smartModel.DraftTypeSchedule, Status: smartModel.DraftStatusDraft, Payload: common.JSONMap{"clientKey": "cache-shared-key", "title": "retry title", "date": "2030-01-03", "time": "09:15"}}
		bad := smartModel.SmartDraft{UserID: 42, DraftType: smartModel.DraftTypeSchedule, Status: smartModel.DraftStatusDraft, Payload: common.JSONMap{"clientKey": "bad-cache-key", "title": "invalid fixture", "date": "invalid", "time": "09:15"}}
		archived := retry
		archived.DeletedAt = gorm.DeletedAt{Time: time.Now(), Valid: true}
		for _, row := range []*smartModel.SmartDraft{&retry, &bad, &archived} {
			if err := orm.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		result, err = Smart.AcceptDraft(ctx, 42, authority, "fixture", retry.ID)
		reused, ok := result.(scheduleResponse.WorkSchedule)
		if err != nil || !ok || reused.ID != created.ID || reused.Title != "owner schedule" {
			t.Fatalf("owned create-once retry changed the schedule: %+v, %v", result, err)
		}
		if result, err := Smart.AcceptDraft(ctx, 42, authority, "fixture", bad.ID); err == nil || result != nil {
			t.Fatalf("invalid payload did not revert: %+v, %v", result, err)
		}
		if _, err := Smart.AcceptDraft(ctx, 42, authority, "fixture", archived.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("soft deleted draft accepted: %v", err)
		}
		rows, err := Smart.Drafts(42, smartModel.DraftTypeSchedule)
		if err != nil || len(rows) != 3 {
			t.Fatalf("public draft state after accept and revert: %+v, %v", rows, err)
		}
		for _, row := range rows {
			if row.ID == bad.ID {
				if row.Status != smartModel.DraftStatusDraft || row.LastError == "" {
					t.Fatalf("failed draft is not retryable: %+v", row)
				}
			} else if row.Status != smartModel.DraftStatusAccepted {
				t.Fatalf("successful draft is not accepted: %+v", row)
			}
		}
		owned, err := scheduleService.WorkSchedule.List(ctx, 42)
		if err != nil || len(owned) != 1 || owned[0].ID != created.ID {
			t.Fatalf("accept retries changed owned schedules: %+v, %v", owned, err)
		}
		peers, err := scheduleService.WorkSchedule.List(ctx, 43)
		if err != nil || len(peers) != 1 || peers[0].ID != peer.ID || peers[0].Title != "peer schedule" {
			t.Fatalf("accept modified the peer schedule: %+v, %v", peers, err)
		}
	})
}
