package service

import (
	"context"
	"strconv"
	"testing"

	"github.com/WangMi2022/mit-assets-admin/server/model/common"
	scheduleModel "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	scheduleService "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/service"
	smartModel "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"github.com/WangMi2022/mit-assets-admin/server/utils"
	"gorm.io/gorm"
)

const scheduleDraftTestAuthority = 870015

func setupScheduleDraftTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupSmartTestDB(t)
	t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "")
	subject := strconv.Itoa(scheduleDraftTestAuthority)
	enforcer := utils.GetCasbin()
	if enforcer == nil {
		t.Fatal("fixture Casbin enforcer unavailable")
	}
	// Other smart tests can have initialized the shared enforcer with a now
	// closed fixture DB. This policy is in-memory and removed after the test.
	enforcer.EnableAutoSave(false)
	t.Cleanup(func() {
		if _, err := enforcer.RemovePolicy(subject, "/workSchedule/create", "POST"); err != nil {
			t.Error(err)
		}
		if err := enforcer.InvalidateCache(); err != nil {
			t.Error(err)
		}
		enforcer.EnableAutoSave(true)
	})
	if added, err := enforcer.AddPolicy(subject, "/workSchedule/create", "POST"); err != nil || !added {
		t.Fatalf("add fixture policy: added %t, error %v", added, err)
	}
	return db
}

func scheduleDraftFixture(t *testing.T, db *gorm.DB, userID uint, payload common.JSONMap) smartModel.SmartDraft {
	t.Helper()
	draft := smartModel.SmartDraft{UserID: userID, DraftType: smartModel.DraftTypeSchedule, Status: smartModel.DraftStatusDraft, Payload: payload}
	if err := db.Create(&draft).Error; err != nil {
		t.Fatal(err)
	}
	return draft
}

func TestScheduleDraftValidationBeforeReuse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
		value any
		dual  bool
	}{
		{name: "invalid date", field: "date", value: "not-a-date"},
		{name: "blank key", field: "clientKey", value: "  "},
		{name: "missing key", field: "clientKey"},
		{name: "numeric key", field: "clientKey", value: 42},
		{name: "missing title", field: "title"},
		{name: "numeric title", field: "title", value: 42},
		{name: "missing time", field: "time"},
		{name: "failed tenant prerequisites", dual: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupScheduleDraftTestDB(t)
			ctx := context.Background()
			payload := scheduleRequest.WorkScheduleUpsert{ClientKey: "smart-fixture-key", Title: "existing", Date: "2030-01-03", Time: "09:15", Type: "announcement"}
			existing, err := scheduleService.WorkSchedule.Create(ctx, 1, payload)
			if err != nil {
				t.Fatal(err)
			}
			fields := common.JSONMap{"clientKey": payload.ClientKey, "title": "retry", "date": payload.Date, "time": payload.Time}
			if tc.field != "" {
				if tc.value == nil {
					delete(fields, tc.field)
				} else {
					fields[tc.field] = tc.value
				}
			}
			draft := scheduleDraftFixture(t, db, 1, fields)
			if tc.dual {
				t.Setenv("MAA_SCHEDULE_TENANT_DUAL_WRITE", "true")
			}
			result, err := Smart.AcceptDraft(ctx, 1, scheduleDraftTestAuthority, "fixture", draft.ID)
			if err == nil || result != nil {
				t.Fatalf("failed draft must not be accepted; got result %+v, error %v", result, err)
			}
			drafts, err := Smart.Drafts(1, smartModel.DraftTypeSchedule)
			if err != nil || len(drafts) != 1 || drafts[0].Status != smartModel.DraftStatusDraft || drafts[0].LastError == "" {
				t.Fatalf("failed draft must remain retryable with an error: %+v, %v", drafts, err)
			}
			rows, err := scheduleService.WorkSchedule.List(ctx, 1)
			if err != nil || len(rows) != 1 || rows[0].ID != existing.ID || rows[0].Title != "existing" {
				t.Fatalf("failed draft changed schedules: %+v, %v", rows, err)
			}
		})
	}
}

func TestScheduleDraftRetriesStayOwnedAndTyped(t *testing.T) {
	for _, tc := range []struct {
		name          string
		existingOwner uint
		deleted       bool
	}{
		{name: "fresh create"},
		{name: "owned retry", existingOwner: 1},
		{name: "same key for a different owner", existingOwner: 2},
		{name: "deleted key cannot be revived", existingOwner: 1, deleted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupScheduleDraftTestDB(t)
			ctx := context.Background()
			payload := scheduleRequest.WorkScheduleUpsert{ClientKey: "smart-fixture-key", Title: "existing", Date: "2030-01-03", Time: "09:15", Type: "announcement"}
			var existing scheduleResponse.WorkSchedule
			var err error
			if tc.existingOwner != 0 {
				existing, err = scheduleService.WorkSchedule.Create(ctx, tc.existingOwner, payload)
				if err != nil {
					t.Fatal(err)
				}
				if tc.deleted {
					if err := db.Delete(&scheduleModel.WorkSchedule{}, existing.ID).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			draft := scheduleDraftFixture(t, db, 1, common.JSONMap{"clientKey": "  " + payload.ClientKey + "  ", "title": "new draft", "date": payload.Date, "time": payload.Time})
			result, err := Smart.AcceptDraft(ctx, 1, scheduleDraftTestAuthority, "fixture", draft.ID)
			if tc.deleted {
				if err == nil || result != nil {
					t.Fatalf("deleted key accepted: %+v, %v", result, err)
				}
			} else {
				created, ok := result.(scheduleResponse.WorkSchedule)
				if err != nil || !ok || created.ID == 0 || created.Date != payload.Date || created.Time != payload.Time {
					t.Fatalf("create and retry must use the response contract: %+v, %v", result, err)
				}
				if tc.existingOwner == 1 {
					if created.ID != existing.ID || created.Title != "existing" {
						t.Fatalf("owned retry changed persisted data: %+v", created)
					}
				} else if created.ID == existing.ID || created.Title != "new draft" {
					t.Fatalf("fresh create returned another user's data: %+v", created)
				}
				if _, err := Smart.AcceptDraft(ctx, 1, scheduleDraftTestAuthority, "fixture", draft.ID); err == nil {
					t.Fatal("accepted draft was confirmed twice")
				}
			}
			drafts, err := Smart.Drafts(1, smartModel.DraftTypeSchedule)
			wantStatus := smartModel.DraftStatusAccepted
			if tc.deleted {
				wantStatus = smartModel.DraftStatusDraft
			}
			if err != nil || len(drafts) != 1 || drafts[0].Status != wantStatus {
				t.Fatalf("draft state: %+v, %v", drafts, err)
			}
			var count int64
			wantCount := int64(1)
			if tc.existingOwner == 2 {
				wantCount = 2
			}
			if err := db.Unscoped().Model(&scheduleModel.WorkSchedule{}).Count(&count).Error; err != nil || count != wantCount {
				t.Fatalf("stored schedules = %d, want %d, error %v", count, wantCount, err)
			}
		})
	}
}

func TestScheduleDraftRejectsOtherUsersAndMissingPermission(t *testing.T) {
	for _, tc := range []struct{ userID, authorityID uint }{{2, scheduleDraftTestAuthority}, {1, 0}} {
		t.Run(strconv.Itoa(int(tc.userID)), func(t *testing.T) {
			db := setupScheduleDraftTestDB(t)
			draft := scheduleDraftFixture(t, db, 1, common.JSONMap{"clientKey": "private-key", "title": "private", "date": "2030-01-03", "time": "09:15"})
			result, err := Smart.AcceptDraft(context.Background(), tc.userID, tc.authorityID, "fixture", draft.ID)
			if err == nil || result != nil {
				t.Fatalf("unavailable draft accepted: %+v, %v", result, err)
			}
			drafts, err := Smart.Drafts(1, smartModel.DraftTypeSchedule)
			if err != nil || len(drafts) != 1 || drafts[0].Status != smartModel.DraftStatusDraft || drafts[0].LastError != "" {
				t.Fatalf("unauthorized request changed the draft: %+v, %v", drafts, err)
			}
			var count int64
			if err := db.Model(&scheduleModel.WorkSchedule{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("unauthorized request created schedules: %d, %v", count, err)
			}
		})
	}
}
