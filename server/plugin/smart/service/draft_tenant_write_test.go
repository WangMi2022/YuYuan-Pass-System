package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/WangMi2022/mit-assets-admin/server/model/common"
	smartModel "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
)

func TestSmartDraftTenantWriteRequiresPostgres(t *testing.T) {
	db := setupScheduleDraftTestDB(t)
	t.Setenv("MAA_SMART_DRAFT_TENANT_READ", "")
	draft := scheduleDraftFixture(t, db, 1, common.JSONMap{"clientKey": "strict-key", "title": "strict draft", "date": "2030-01-03", "time": "09:15"})
	t.Setenv("MAA_SMART_DRAFT_TENANT_WRITE", " TrUe ")
	if result, err := Smart.AcceptDraft(context.Background(), 1, scheduleDraftTestAuthority, "fixture", draft.ID); err == nil || result != nil {
		t.Fatalf("strict confirmation must reject SQLite without fallback: %+v, %v", result, err)
	}
	rows, err := Smart.Drafts(1, "")
	if err != nil || len(rows) != 1 || rows[0].Status != smartModel.DraftStatusDraft || rows[0].LastError != "" {
		t.Fatalf("rejected confirmation changed the draft: %+v, %v", rows, err)
	}
}

func TestSmartDraftTenantWriteOffKeepsLegacySQLiteAcceptanceAndError(t *testing.T) {
	for _, flag := range []string{"", "false", "invalid", "1"} {
		t.Run("flag="+flag, func(t *testing.T) {
			db := setupScheduleDraftTestDB(t)
			t.Setenv(smartDraftTenantWriteEnv, flag)
			t.Setenv("MAA_SMART_DRAFT_TENANT_READ", "")
			draft := scheduleDraftFixture(t, db, 1, common.JSONMap{"clientKey": "legacy-off", "title": "legacy draft", "date": "invalid", "time": "09:15"})
			result, original := Smart.AcceptDraft(context.Background(), 1, scheduleDraftTestAuthority, "fixture", draft.ID)
			if original == nil || result != nil {
				t.Fatalf("legacy validation: %+v %v", result, original)
			}
			rows, err := Smart.Drafts(1, "")
			if err != nil || len(rows) != 1 || rows[0].Status != smartModel.DraftStatusDraft || rows[0].LastError != original.Error() {
				t.Fatalf("legacy last_error changed: %+v %v", rows, err)
			}
			if err := db.Model(&draft).Update("payload", common.JSONMap{"clientKey": "legacy-off", "title": "legacy draft", "date": "2030-01-03", "time": "09:15"}).Error; err != nil {
				t.Fatal(err)
			}
			result, err = Smart.AcceptDraft(context.Background(), 1, scheduleDraftTestAuthority, "fixture", draft.ID)
			if err != nil || result == nil {
				t.Fatalf("flag-off SQLite success changed: %+v %v", result, err)
			}
		})
	}
}

func TestSmartDraftTenantWriteBlocksUnverifiedDependenciesBeforeQueries(t *testing.T) {
	for _, status := range []string{smartModel.DraftStatusDraft, smartModel.DraftStatusProcessing, smartModel.DraftStatusAccepted, "expired"} {
		t.Run(status, func(t *testing.T) {
			db := setupScheduleDraftTestDB(t)
			draft := scheduleDraftFixture(t, db, 1, common.JSONMap{"title": "existing"})
			storedStatus := status
			if status == "expired" {
				storedStatus = smartModel.DraftStatusDraft
			}
			if err := db.Model(&draft).Updates(map[string]any{"source_id": 10, "status": storedStatus}).Error; err != nil {
				t.Fatal(err)
			}
			if status == "expired" {
				if err := db.Model(&draft).Update("expires_at", time.Now().Add(-time.Hour)).Error; err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("MAA_SMART_DRAFT_TENANT_WRITE", " TrUe ")
			queries := 0
			if err := db.Callback().Query().Before("gorm:query").Register("r31_dependency_query", func(*gorm.DB) { queries++ }); err != nil {
				t.Fatal(err)
			}
			// The announcement source now has a verified contract (datascope.AnnouncementSource),
			// so the strict branch runs instead of a blanket refusal. On SQLite it must still
			// refuse before any legacy lookup: the strict path requires PostgreSQL and never
			// falls back to the unscoped query.
			if _, err := Smart.AnnouncementDraft(context.Background(), 1, 10); err == nil || queries != 0 {
				t.Fatalf("announcement strict branch fell back to the legacy lookup: %v, queries=%d", err, queries)
			}
			if _, err := Smart.OperationDraft(1, scheduleDraftTestAuthority, OperationDraftInput{OperationType: "borrow", AssetIDs: []uint{1}}); !errors.Is(err, errSmartDraftDependencyUnverified) || queries != 0 {
				t.Fatalf("asset dependency used legacy path: %v, queries=%d", err, queries)
			}
		})
	}
}
