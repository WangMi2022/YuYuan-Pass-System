package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

const (
	inboxOwner = 42
	inboxPeer  = 43
)

func TestScheduleInboxRequiresOwnedActiveParent(t *testing.T) {
	db := openScheduleInboxFixture(t)
	verifyScheduleInbox(t, db)
}

func openScheduleInboxFixture(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func verifyScheduleInbox(t *testing.T, db *gorm.DB) {
	t.Helper()
	previous := global.MAA_DB
	global.MAA_DB = db
	t.Cleanup(func() { global.MAA_DB = previous })

	p := model.WorkSchedule{Title: "fixture", ScheduleDate: "2030-01-05", ScheduleTime: "09:00", Type: "task"}
	parents := []model.WorkSchedule{p, p, p}
	parents[0].UserID, parents[0].ClientKey = inboxOwner, "owned"
	parents[1].UserID, parents[1].ClientKey = inboxPeer, "peer"
	parents[2].UserID, parents[2].ClientKey = inboxOwner, "archived"
	if err := db.Create(&parents).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&parents[2]).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Date(2030, time.January, 5, 9, 0, 0, 0, time.UTC)
	fixture := []struct {
		label   string
		owner   uint
		parent  uint
		read    bool
		deleted bool
	}{
		{label: "old-unread", owner: inboxOwner, parent: parents[0].ID},
		{label: "new-unread", owner: inboxOwner, parent: parents[0].ID},
		{label: "already-read", owner: inboxOwner, parent: parents[0].ID, read: true},
		{label: "archived-parent", owner: inboxOwner, parent: parents[2].ID},
		{label: "absent-parent", owner: inboxOwner, parent: parents[2].ID + 1000},
		{label: "different-parent-owner", owner: inboxOwner, parent: parents[1].ID},
		{label: "already-read-invalid-parent", owner: inboxOwner, parent: parents[1].ID, read: true},
		{label: "peer-unread", owner: inboxPeer, parent: parents[1].ID},
		{label: "archived-reminder", owner: inboxOwner, parent: parents[0].ID, deleted: true},
	}
	ids := make(map[string]uint, len(fixture))
	for i, f := range fixture {
		n := model.WorkScheduleNotification{UserID: f.owner, ScheduleID: f.parent, Title: f.label, OccurrenceAt: now.Add(time.Duration(i) * time.Minute)}
		if f.read {
			n.ReadAt = &now
		}
		if err := db.Create(&n).Error; err != nil {
			t.Fatal(err)
		}
		if f.deleted {
			if err := db.Delete(&n).Error; err != nil {
				t.Fatal(err)
			}
		}
		ids[f.label] = n.ID
	}

	assertScheduleInbox(t, inboxOwner, 1, 2, ids["new-unread"])
	assertScheduleInbox(t, inboxOwner, 12, 2, ids["new-unread"], ids["old-unread"])
	assertScheduleInbox(t, inboxPeer, 12, 1, ids["peer-unread"])

	ctx := context.Background()
	for _, label := range []string{"archived-parent", "absent-parent", "different-parent-owner", "already-read-invalid-parent", "peer-unread", "archived-reminder"} {
		if err := WorkSchedule.MarkNotificationRead(ctx, inboxOwner, ids[label]); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("mark %s: got %v, want the same error as a missing reminder", label, err)
		}
	}
	if err := WorkSchedule.MarkNotificationRead(ctx, inboxOwner, ids["new-unread"]+1000); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("mark missing reminder: %v", err)
	}
	for _, label := range []string{"new-unread", "new-unread", "already-read"} {
		if err := WorkSchedule.MarkNotificationRead(ctx, inboxOwner, ids[label]); err != nil {
			t.Fatalf("mark %s: %v", label, err)
		}
	}
	assertScheduleInbox(t, inboxOwner, 12, 1, ids["old-unread"])
	for range 2 {
		if err := WorkSchedule.MarkAllNotificationsRead(ctx, inboxOwner); err != nil {
			t.Fatal(err)
		}
	}
	assertScheduleInbox(t, inboxOwner, 12, 0)
	assertScheduleInbox(t, inboxPeer, 12, 1, ids["peer-unread"])
	var alreadyRead model.WorkScheduleNotification
	if err := db.First(&alreadyRead, ids["already-read"]).Error; err != nil || alreadyRead.ReadAt == nil || !alreadyRead.ReadAt.Equal(now) {
		t.Fatalf("marking again must preserve the existing read timestamp: %v", err)
	}

	// Repair synthetic historical links so that previously unavailable rows
	// return to the inbox. They must not have been marked while unavailable.
	repaired := []uint{ids["different-parent-owner"], ids["absent-parent"], ids["archived-parent"]}
	if err := db.Model(&model.WorkScheduleNotification{}).Where("id IN ?", repaired).
		Update("schedule_id", parents[0].ID).Error; err != nil {
		t.Fatal(err)
	}
	assertScheduleInbox(t, inboxOwner, 12, 3, repaired...)
}

func assertScheduleInbox(t *testing.T, userID uint, limit int, unread int64, want ...uint) {
	t.Helper()
	inbox, err := WorkSchedule.Notifications(context.Background(), userID, limit)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]uint, 0, len(inbox.List))
	for _, n := range inbox.List {
		got = append(got, n.ID)
	}
	if inbox.UnreadCount != unread || !slices.Equal(got, want) {
		t.Fatalf("inbox unread = %d, items = %v; want %d, %v", inbox.UnreadCount, got, unread, want)
	}
}
