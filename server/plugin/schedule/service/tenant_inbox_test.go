package service

import (
	"context"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
)

func TestTenantInboxNeverFallsBackOnUnsupportedDatabase(t *testing.T) {
	db := openScheduleInboxFixture(t)
	previous := global.MAA_DB
	global.MAA_DB = db
	t.Cleanup(func() { global.MAA_DB = previous })
	t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "")
	parent := model.WorkSchedule{UserID: 7, ClientKey: "inbox", Title: "fixture", ScheduleDate: "2030-01-04", ScheduleTime: "09:00", Type: "task"}
	if err := db.Create(&parent).Error; err != nil {
		t.Fatal(err)
	}
	reminder := model.WorkScheduleNotification{UserID: 7, ScheduleID: parent.ID, Title: "fixture", OccurrenceAt: time.Now()}
	if err := db.Create(&reminder).Error; err != nil {
		t.Fatal(err)
	}
	assertScheduleInbox(t, 7, 1, 1, reminder.ID)
	t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "true")
	ctx := context.Background()
	if result, err := WorkSchedule.Notifications(ctx, 7, 1); err == nil || result.UnreadCount != 0 || len(result.List) != 0 {
		t.Errorf("tenant inbox fell back to legacy data: %+v, %v", result, err)
	}
	if err := WorkSchedule.MarkNotificationRead(ctx, 7, reminder.ID); err == nil {
		t.Error("tenant marking fell back to legacy update")
	}
	if err := WorkSchedule.MarkAllNotificationsRead(ctx, 7); err == nil {
		t.Error("tenant mark-all fell back to legacy update")
	}
	t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "")
	assertScheduleInbox(t, 7, 1, 1, reminder.ID)
}
