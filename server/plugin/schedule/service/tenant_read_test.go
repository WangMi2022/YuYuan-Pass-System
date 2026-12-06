package service

import (
	"context"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestScheduleTenantCalendarReadRequiresPostgres(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.AutoMigrate(&model.WorkSchedule{}); err != nil {
		t.Fatal(err)
	}
	previous := global.MAA_DB
	global.MAA_DB = db
	t.Cleanup(func() { global.MAA_DB = previous })
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "")
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "")
	ctx := context.Background()
	created, err := WorkSchedule.Create(ctx, 7, scheduleRequest.WorkScheduleUpsert{
		Title: "legacy calendar", Date: "2030-01-04", Time: "09:15", Type: "task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := WorkSchedule.List(ctx, 7); err != nil || len(rows) != 1 || rows[0].ID != created.ID {
		t.Fatalf("default-off legacy list changed: %v, %v", rows, err)
	}
	t.Setenv("MAA_SCHEDULE_TENANT_CALENDAR_READ", "true")
	if rows, err := WorkSchedule.List(ctx, 7); err == nil || rows != nil {
		t.Fatalf("tenant calendar fell back to an unscoped list: %v, %v", rows, err)
	}
	day := time.Date(2030, time.January, 4, 0, 0, 0, 0, time.Local)
	if rows, err := WorkSchedule.ListOccurrences(ctx, 7, day, day); err == nil || rows != nil {
		t.Fatalf("tenant occurrences fell back to legacy rows: %v, %v", rows, err)
	}
}
