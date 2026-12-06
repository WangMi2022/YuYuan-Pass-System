package service

import (
	"context"
	"testing"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestLegacyImportPreservesPersonalHistoryOnLegacySchema(t *testing.T) {
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_EDIT", "")
	orm, err := gorm.Open(sqlite.Open("file:legacy-schedule-import?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := orm.AutoMigrate(&model.WorkSchedule{}, &model.WorkScheduleNotification{}); err != nil {
		t.Fatal(err)
	}
	pool, err := orm.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	previous := global.MAA_DB
	global.MAA_DB = orm
	t.Cleanup(func() { global.MAA_DB = previous })
	ctx := context.Background()
	peer := scheduleRequest.WorkScheduleUpsert{ClientKey: "b", Title: "peer history", Date: "2030-01-05", Time: "09:00", Type: "task"}
	if count, err := WorkSchedule.ImportLegacy(ctx, 43, scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{peer}}); err != nil || count != 1 {
		t.Fatalf("peer import: created=%d error=%v", count, err)
	}
	peerRows, err := WorkSchedule.List(ctx, 43)
	if err != nil || len(peerRows) != 1 {
		t.Fatalf("peer history: %+v, %v", peerRows, err)
	}
	first := peer
	first.ID, first.Title = peerRows[0].ID, "first local version"
	second := first
	second.ClientKey, second.Title = "a", "another local entry"
	duplicate := first
	duplicate.ClientKey, duplicate.Title, duplicate.Date = " b ", "ignored duplicate", "invalid duplicate date"
	payload := scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{first, second, duplicate}}
	if count, err := WorkSchedule.ImportLegacy(ctx, 42, payload); err != nil || count != 2 {
		t.Fatalf("first import with a duplicate: created=%d error=%v", count, err)
	}
	rows, err := WorkSchedule.List(ctx, 42)
	if err != nil || len(rows) != 2 {
		t.Fatalf("personal history: %+v, %v", rows, err)
	}
	var firstID uint
	for _, row := range rows {
		if row.ID == peerRows[0].ID {
			t.Fatal("client-supplied ID reused another user's schedule")
		}
		switch row.Title {
		case "first local version":
			firstID = row.ID
		case "another local entry":
		default:
			t.Fatalf("first occurrence of the trimmed key did not win: %+v", row)
		}
	}
	if firstID == 0 {
		t.Fatal("first local version is missing")
	}
	first.Title = "attempted retry overwrite"
	if count, err := WorkSchedule.ImportLegacy(ctx, 42, scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{first}}); err != nil || count != 0 {
		t.Fatalf("existing-key retry: created=%d error=%v", count, err)
	}
	rows, err = WorkSchedule.List(ctx, 42)
	if err != nil || len(rows) != 2 {
		t.Fatalf("history after retry: %+v, %v", rows, err)
	}
	unchanged := false
	for _, row := range rows {
		if row.ID == firstID && row.Title == "first local version" {
			unchanged = true
		}
	}
	if !unchanged {
		t.Fatalf("retry overwrote the first local version: %+v", rows)
	}
	if err := WorkSchedule.Delete(ctx, 42, firstID); err != nil {
		t.Fatal(err)
	}
	if count, err := WorkSchedule.ImportLegacy(ctx, 42, payload); err != nil || count != 0 {
		t.Fatalf("soft-deleted key was recreated: created=%d error=%v", count, err)
	}
	valid := second
	valid.ClientKey = "new-valid-key"
	invalid := second
	invalid.ClientKey, invalid.Date = "new-invalid-key", "invalid date"
	if count, err := WorkSchedule.ImportLegacy(ctx, 42, scheduleRequest.LegacyScheduleImport{Schedules: []scheduleRequest.WorkScheduleUpsert{valid, invalid}}); err == nil || count != 0 {
		t.Fatalf("invalid batch: created=%d error=%v", count, err)
	}
	if rows, err := WorkSchedule.List(ctx, 42); err != nil || len(rows) != 1 || rows[0].Title != "another local entry" {
		t.Fatalf("retry or invalid batch changed personal history: %+v, %v", rows, err)
	}
	if rows, err := WorkSchedule.List(ctx, 43); err != nil || len(rows) != 1 || rows[0].ID != peerRows[0].ID || rows[0].Title != "peer history" {
		t.Fatalf("import changed another user's history: %+v, %v", rows, err)
	}
}
