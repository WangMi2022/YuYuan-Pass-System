package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	commonRequest "github.com/WangMi2022/mit-assets-admin/server/model/common/request"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/announcement/model"
	announcementRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/announcement/model/request"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/datatypes"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// This suite uses only the explicitly supplied disposable, loopback fixture.
// Its public service calls run on one cached backend across the fixture DDL.
func TestAnnouncementModelExpansionPostgres(t *testing.T) {
	dsn := os.Getenv("MAA_DATASCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("run with the disposable PostgreSQL fixture")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || cfg.Database != "maa_datascope_test" || cfg.User != "maa_fixture" || len(cfg.Fallbacks) != 0 {
		t.Fatal("requires the loopback maa_datascope_test fixture with no fallback")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	cfg.StatementCacheCapacity = 512
	fixture := func(t *testing.T) (*gorm.DB, *sql.DB, func(string)) {
		t.Helper()
		// Each vertical slice gets its own bounded context, not a shared suite deadline.
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		t.Cleanup(cancel)
		pool := stdlib.OpenDB(*cfg)
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)
		t.Cleanup(func() { _ = pool.Close() })
		var database, user string
		var backendPID int
		if err := pool.QueryRowContext(ctx, `SELECT current_database(), current_user, pg_backend_pid()`).Scan(&database, &user, &backendPID); err != nil || database != "maa_datascope_test" || user != "maa_fixture" {
			t.Fatalf("unexpected fixture database or role: %v", err)
		}
		schema := "announcement_expand_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := pool.ExecContext(ctx, `CREATE SCHEMA `+schema+`; SET search_path = `+schema); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			if _, err := pool.ExecContext(cleanup, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
				t.Error(err)
			}
		})
		orm, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: pool}), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		orm = orm.WithContext(ctx)
		if err := orm.AutoMigrate(&model.Info{}, &model.Read{}); err != nil {
			t.Fatal(err)
		}
		if err := orm.Exec(`CREATE TABLE sys_users (id bigint PRIMARY KEY, username text, nick_name text); INSERT INTO sys_users VALUES (42, 'fixture-editor', 'Fixture Editor')`).Error; err != nil {
			t.Fatal(err)
		}
		previous := global.MAA_DB
		global.MAA_DB = orm
		t.Cleanup(func() { global.MAA_DB = previous })
		checkBackend := func() {
			t.Helper()
			var current int
			if err := pool.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&current); err != nil || current != backendPID {
				t.Fatalf("cached backend changed: before=%d after=%d error=%v", backendPID, current, err)
			}
			t.Logf("cached backend PID unchanged: %d", current)
		}
		t.Cleanup(checkBackend)
		return orm, pool, func(table string) {
			t.Helper()
			if table != "gva_announcements_info" && table != "gva_announcement_reads" {
				t.Fatal("unexpected fixture expansion table")
			}
			// Confirm an actual service SELECT is cached before changing its row type.
			var prepared int
			if err := pool.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_prepared_statements WHERE statement LIKE 'SELECT %' AND statement LIKE $1 AND statement NOT LIKE '%COUNT(%' AND statement NOT LIKE '%pg_prepared_statements%'`, `%"`+table+`"%`).Scan(&prepared); err != nil || prepared == 0 {
				t.Fatalf("service SELECT was not prepared: count=%d error=%v", prepared, err)
			}
			t.Logf("prepared service SELECTs before expansion: %d", prepared)
			checkBackend()
			if _, err := pool.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN tenant_id bigint CHECK (tenant_id IS NULL), ADD COLUMN department_id bigint CHECK (department_id IS NULL), ADD COLUMN future_owner text CHECK (future_owner IS NULL)`); err != nil {
				t.Fatal(err)
			}
			checkBackend()
		}
	}
	checkFields := func(t *testing.T, got, want model.Info) {
		t.Helper()
		if got.ID != want.ID || got.Title != want.Title || got.Content != want.Content || got.Status != want.Status || !reflect.DeepEqual(got.UserID, want.UserID) || !reflect.DeepEqual(got.Attachments, want.Attachments) || got.DeletedAt.Valid != want.DeletedAt.Valid || !got.CreatedAt.Equal(want.CreatedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) || (got.PublishedAt == nil) != (want.PublishedAt == nil) || (got.PublishedAt != nil && !got.PublishedAt.Equal(*want.PublishedAt)) {
			t.Fatalf("public read lost model fields: got %+v want %+v", got, want)
		}
	}

	t.Run("Get cached all fields nullable and soft deletion", func(t *testing.T) {
		orm, _, expand := fixture(t)
		born := time.Date(2025, 1, 3, 9, 15, 0, 0, time.UTC)
		published := born.Add(time.Hour)
		user := 42
		rows := []model.Info{
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born, UpdatedAt: born.Add(time.Minute)}, Title: "full fields", Content: "body", UserID: &user, Attachments: datatypes.JSON(`[{"name": "fixture.pdf"}]`), Status: "published", PublishedAt: &published},
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born, UpdatedAt: born}, Title: "nullable", Content: "nullable body", Status: "draft"},
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born, UpdatedAt: born, DeletedAt: gorm.DeletedAt{Time: born, Valid: true}}, Title: "archived", Content: "hidden", Status: "published"},
		}
		if err := orm.Create(&rows).Error; err != nil {
			t.Fatal(err)
		}
		check := func() {
			t.Helper()
			for _, want := range rows[:2] {
				got, err := Info.GetInfo(fmt.Sprint(want.ID))
				if err != nil {
					t.Fatalf("GetInfo cached read: %v", err)
				}
				checkFields(t, got, want)
			}
			for _, id := range []uint{rows[2].ID, 99999} {
				if _, err := Info.GetInfo(fmt.Sprint(id)); !errors.Is(err, gorm.ErrRecordNotFound) {
					t.Fatalf("GetInfo missing or soft-deleted: %v", err)
				}
			}
		}
		check()
		expand("gva_announcements_info")
		check()
	})

	t.Run("Update cached lifecycle editor and attachments", func(t *testing.T) {
		_, _, expand := fixture(t)
		user := 42
		item := model.Info{Title: " draft ", Content: " body ", UserID: &user, Status: "draft", Attachments: datatypes.JSON(`[{"name": "old.pdf"}]`)}
		if published, err := Info.CreateInfo(&item); err != nil || published || item.PublishedAt != nil || item.Title != "draft" || item.Content != "body" {
			t.Fatalf("create normalized draft: %+v published=%t error=%v", item, published, err)
		}
		// Warm exactly UpdateInfo's primary-key lookup, not GetInfo's different SQL.
		if published, err := Info.UpdateInfo(item); err != nil || published {
			t.Fatalf("warm draft update: published=%t error=%v", published, err)
		}
		expand("gva_announcements_info")
		item.Status, item.Title, item.Content = "published", " first publish ", " revised body "
		editor := 43
		item.UserID, item.Attachments = &editor, datatypes.JSON(`[{"name": "revised.pdf"}]`)
		if published, err := Info.UpdateInfo(item); err != nil || !published {
			t.Fatalf("first publish after expansion: published=%t error=%v", published, err)
		}
		first, err := Info.GetInfo(fmt.Sprint(item.ID))
		if err != nil || first.PublishedAt == nil || first.Title != "first publish" || first.Content != "revised body" || first.UserID == nil || *first.UserID != 43 || string(first.Attachments) != `[{"name": "revised.pdf"}]` || !first.CreatedAt.Equal(item.CreatedAt.Truncate(time.Microsecond)) {
			t.Fatalf("published fields: %+v error=%v", first, err)
		}
		item.Title = "published edit"
		if published, err := Info.UpdateInfo(item); err != nil || published {
			t.Fatalf("published edit must not notify again: %t %v", published, err)
		}
		again, err := Info.GetInfo(fmt.Sprint(item.ID))
		if err != nil || again.PublishedAt == nil || !again.PublishedAt.Equal(*first.PublishedAt) {
			t.Fatalf("published edit changed publication time: %+v %v", again, err)
		}
		item.Status, item.UserID, item.Attachments = "draft", nil, nil
		if published, err := Info.UpdateInfo(item); err != nil || published {
			t.Fatalf("return to draft: %t %v", published, err)
		}
		draft, err := Info.GetInfo(fmt.Sprint(item.ID))
		if err != nil || draft.PublishedAt != nil || draft.UserID != nil || len(draft.Attachments) != 0 || draft.Status != "draft" {
			t.Fatalf("draft must clear publication, editor and attachments: %+v %v", draft, err)
		}
		item.Status = "published"
		if published, err := Info.UpdateInfo(item); err != nil || !published {
			t.Fatalf("republish from draft: %t %v", published, err)
		}
		republished, err := Info.GetInfo(fmt.Sprint(item.ID))
		if err != nil || republished.PublishedAt == nil || !republished.PublishedAt.After(*first.PublishedAt) {
			t.Fatalf("republish must receive fresh publication time: %+v %v", republished, err)
		}
		// Create remains unchanged and leaves all unknown ownership columns NULL.
		created := model.Info{Title: " new ", Content: " content "}
		if published, err := Info.CreateInfo(&created); err != nil || !published || created.Status != "published" || created.PublishedAt == nil {
			t.Fatalf("default create after expansion: %+v %t %v", created, published, err)
		}
		if err := Info.DeleteInfo(fmt.Sprint(item.ID)); err != nil {
			t.Fatal(err)
		}
		if published, err := Info.UpdateInfo(item); !errors.Is(err, gorm.ErrRecordNotFound) || published {
			t.Fatalf("update soft-deleted announcement: %t %v", published, err)
		}
		item.ID = 99999
		if published, err := Info.UpdateInfo(item); !errors.Is(err, gorm.ErrRecordNotFound) || published {
			t.Fatalf("update missing announcement: %t %v", published, err)
		}
		item.ID = 0
		if published, err := Info.UpdateInfo(item); err == nil || published {
			t.Fatalf("missing id accepted: %t %v", published, err)
		}
	})

	t.Run("List cached fields filters totals pagination and null publication fallback", func(t *testing.T) {
		orm, _, expand := fixture(t)
		born := time.Date(2025, 1, 3, 9, 15, 0, 0, time.UTC)
		published := born.Add(3 * time.Hour)
		user := 42
		rows := []model.Info{
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born, UpdatedAt: born}, Title: "published first", Content: "full body", UserID: &user, Attachments: datatypes.JSON(`[{"name": "list.pdf"}]`), Status: "published", PublishedAt: &published},
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born.Add(2 * time.Hour), UpdatedAt: born}, Title: "null publication second", Content: "legacy", Status: "published"},
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born.Add(time.Hour), UpdatedAt: born}, Title: "draft third", Content: "draft", Status: "draft"},
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born.Add(4 * time.Hour), UpdatedAt: born, DeletedAt: gorm.DeletedAt{Time: born, Valid: true}}, Title: "hidden", Content: "deleted", Status: "published"},
		}
		if err := orm.Create(&rows).Error; err != nil {
			t.Fatal(err)
		}
		start, end := born.Add(30*time.Minute), born.Add(150*time.Minute)
		check := func() {
			t.Helper()
			cases := []struct {
				name    string
				search  announcementRequest.InfoSearch
				total   int64
				indexes []int
			}{
				{"unfiltered", announcementRequest.InfoSearch{PageInfo: commonRequest.PageInfo{Page: 1, PageSize: 10}}, 3, []int{0, 1, 2}},
				{"published page one", announcementRequest.InfoSearch{Status: " published ", PageInfo: commonRequest.PageInfo{Page: 1, PageSize: 1}}, 2, []int{0}},
				{"published page two", announcementRequest.InfoSearch{Status: " published ", PageInfo: commonRequest.PageInfo{Page: 2, PageSize: 1}}, 2, []int{1}},
				{"time window", announcementRequest.InfoSearch{StartCreatedAt: &start, EndCreatedAt: &end, PageInfo: commonRequest.PageInfo{Page: 1, PageSize: 10}}, 2, []int{1, 2}},
				{"draft window", announcementRequest.InfoSearch{Status: "draft", StartCreatedAt: &start, EndCreatedAt: &end, PageInfo: commonRequest.PageInfo{Page: 1, PageSize: 10}}, 1, []int{2}},
				{"empty page", announcementRequest.InfoSearch{PageInfo: commonRequest.PageInfo{Page: 5, PageSize: 1}}, 3, nil},
			}
			for _, tc := range cases {
				got, total, err := Info.GetInfoInfoList(tc.search)
				if err != nil || total != tc.total || len(got) != len(tc.indexes) {
					t.Fatalf("%s: list=%+v total=%d error=%v", tc.name, got, total, err)
				}
				for i, index := range tc.indexes {
					checkFields(t, got[i], rows[index])
				}
			}
		}
		check()
		expand("gva_announcements_info")
		check()
	})

	t.Run("MarkRead cached first create repeat and notification counts", func(t *testing.T) {
		orm, pool, expand := fixture(t)
		born := time.Date(2025, 1, 3, 9, 15, 0, 0, time.UTC)
		user := 42
		rows := []model.Info{
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born, UpdatedAt: born}, Title: "first", Content: "first body", UserID: &user, Status: "published", PublishedAt: &born},
			{MAA_MODEL: global.MAA_MODEL{CreatedAt: born.Add(time.Hour), UpdatedAt: born}, Title: "second", Content: "second body", Status: "published"},
			{Title: "draft", Content: "draft body", Status: "draft"},
			{MAA_MODEL: global.MAA_MODEL{DeletedAt: gorm.DeletedAt{Time: born, Valid: true}}, Title: "archived", Content: "archived body", Status: "published"},
		}
		if err := orm.Create(&rows).Error; err != nil {
			t.Fatal(err)
		}
		// Read has no public detail endpoint; this authorized scalar fixture probe
		// checks insert-only timestamps and identity. User-visible state uses Notifications.
		readRecord := func(id uint) model.Read {
			t.Helper()
			var got model.Read
			err := pool.QueryRowContext(orm.Statement.Context, `SELECT id, created_at, updated_at, user_id, announcement_id, read_at FROM gva_announcement_reads WHERE user_id = $1 AND announcement_id = $2 AND deleted_at IS NULL`, 42, id).Scan(&got.ID, &got.CreatedAt, &got.UpdatedAt, &got.UserID, &got.AnnouncementID, &got.ReadAt)
			if err != nil || got.ID == 0 || got.UserID != 42 || got.AnnouncementID != id || got.ReadAt.IsZero() || got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
				t.Fatalf("FirstOrCreate omitted required insert fields: %+v error=%v", got, err)
			}
			return got
		}
		checkNotifications := func(unread int64, firstRead, secondRead bool) {
			t.Helper()
			// PostgreSQL itself enforces the read-only contract for both endpoints.
			err := orm.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SET TRANSACTION READ ONLY").Error; err != nil {
					return err
				}
				global.MAA_DB = tx
				defer func() { global.MAA_DB = orm }()
				all, err := Info.Notifications(42, 10)
				if err != nil {
					return err
				}
				if all.UnreadCount != unread || len(all.List) != 2 || all.List[0].ID != rows[1].ID || all.List[1].ID != rows[0].ID || all.List[0].IsRead != secondRead || all.List[1].IsRead != firstRead || all.List[1].Publisher != "Fixture Editor" || all.List[0].Publisher != "系统管理员" {
					return fmt.Errorf("notifications changed: %+v", all)
				}
				pending, err := Info.UnreadNotifications(42, 20)
				if err != nil {
					return err
				}
				if pending.UnreadCount != unread || int64(len(pending.List)) != unread {
					return fmt.Errorf("unread notification count changed: %+v", pending)
				}
				for _, item := range pending.List {
					if item.IsRead || (item.ID == rows[0].ID && firstRead) || (item.ID == rows[1].ID && secondRead) {
						return fmt.Errorf("read announcement leaked to unread list: %+v", item)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		checkNotifications(2, false, false)
		if err := Info.MarkRead(42, rows[0].ID); err != nil {
			t.Fatal(err)
		}
		first := readRecord(rows[0].ID)
		if err := Info.MarkRead(42, rows[0].ID); err != nil {
			t.Fatal(err)
		}
		if got := readRecord(rows[0].ID); !reflect.DeepEqual(got, first) {
			t.Fatalf("repeat before expansion changed read: %+v want %+v", got, first)
		}
		checkNotifications(1, true, false)
		expand("gva_announcement_reads")
		if err := Info.MarkRead(42, rows[0].ID); err != nil {
			t.Fatalf("existing read after expansion: %v", err)
		}
		if got := readRecord(rows[0].ID); !reflect.DeepEqual(got, first) {
			t.Fatalf("repeat after expansion changed read: %+v want %+v", got, first)
		}
		checkNotifications(1, true, false)
		if err := Info.MarkRead(42, rows[1].ID); err != nil {
			t.Fatalf("first read after expansion: %v", err)
		}
		second := readRecord(rows[1].ID)
		if second.ID == first.ID {
			t.Fatal("new read reused an unrelated identity")
		}
		if err := Info.MarkRead(42, rows[1].ID); err != nil {
			t.Fatal(err)
		}
		if got := readRecord(rows[1].ID); !reflect.DeepEqual(got, second) {
			t.Fatalf("repeat changed new read: %+v want %+v", got, second)
		}
		checkNotifications(0, true, true)
		for _, id := range []uint{rows[2].ID, rows[3].ID, 99999} {
			if err := Info.MarkRead(42, id); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("unpublished deleted or missing announcement accepted: id=%d error=%v", id, err)
			}
		}
		if err := Info.MarkRead(0, rows[0].ID); err == nil {
			t.Fatal("zero user accepted")
		}
		if err := Info.MarkRead(42, 0); err == nil {
			t.Fatal("zero announcement accepted")
		}
		checkNotifications(0, true, true)
		peer, err := Info.UnreadNotifications(43, 20)
		if err != nil || peer.UnreadCount != 2 || len(peer.List) != 2 {
			t.Fatalf("one reader changed peer unread state: %+v %v", peer, err)
		}
	})
}
