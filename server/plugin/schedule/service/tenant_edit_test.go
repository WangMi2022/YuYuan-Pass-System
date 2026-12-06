package service

import (
	"context"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
)

func TestTenantCalendarEditNeverFallsBackOnUnsupportedDatabase(t *testing.T) {
	db := openScheduleInboxFixture(t)
	previous := global.MAA_DB
	global.MAA_DB = db
	t.Cleanup(func() { global.MAA_DB = previous })
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
	t.Setenv("MAA_SCHEDULE_TENANT_INBOX", "")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_EDIT", "")
	ctx := context.Background()
	payload := scheduleRequest.WorkScheduleUpsert{Title: "original", Date: "2030-01-05", Time: "09:00", Type: "task", ClientKey: "edit-fixture"}
	parent, err := WorkSchedule.Create(ctx, 7, payload)
	if err != nil {
		t.Fatal(err)
	}
	reminder := model.WorkScheduleNotification{UserID: 7, ScheduleID: parent.ID, Title: "original", OccurrenceAt: time.Date(2030, 1, 5, 9, 0, 0, 0, time.Local)}
	if err := db.Create(&reminder).Error; err != nil {
		t.Fatal(err)
	}
	payload.ID = parent.ID
	payload.Title = "changed"
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_EDIT", "true")
	if updated, err := WorkSchedule.Update(ctx, 7, payload); err == nil || updated.ID != 0 {
		t.Errorf("tenant update fell back to legacy write: %+v, %v", updated, err)
	}
	if err := WorkSchedule.Delete(ctx, 7, parent.ID); err == nil {
		t.Error("tenant delete fell back to legacy write")
	}
	rows, err := WorkSchedule.List(ctx, 7)
	if err != nil || len(rows) != 1 || rows[0].Title != "original" {
		t.Errorf("rejected edit changed calendar: %+v, %v", rows, err)
	}
	assertScheduleInbox(t, 7, 12, 1, reminder.ID)
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_EDIT", "")
	if updated, err := WorkSchedule.Update(ctx, 7, payload); err != nil || updated.Title != "changed" {
		t.Fatalf("default-off update: %+v, %v", updated, err)
	}
	created, err := WorkSchedule.ScanDueNotifications(ctx, reminder.OccurrenceAt)
	if err != nil || len(created) != 1 || created[0].Title != "changed" {
		t.Fatalf("updated occurrence key was not freed: %+v, %v", created, err)
	}
	if err := WorkSchedule.Delete(ctx, 7, parent.ID); err != nil {
		t.Fatal(err)
	}
	rows, err = WorkSchedule.List(ctx, 7)
	if err != nil || len(rows) != 0 {
		t.Fatalf("default-off delete: %+v, %v", rows, err)
	}
	assertScheduleInbox(t, 7, 12, 0)
}
