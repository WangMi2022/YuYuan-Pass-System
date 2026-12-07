package service

import (
	"testing"

	commonRequest "github.com/WangMi2022/mit-assets-admin/server/model/common/request"
	smartModel "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
)

func TestSmartDraftTenantReadRequiresPostgres(t *testing.T) {
	db := setupSmartTestDB(t)
	row := smartModel.SmartDraft{UserID: 7, DraftType: smartModel.DraftTypeSchedule, Status: smartModel.DraftStatusDraft}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"", "false", "invalid"} {
		t.Setenv("MAA_SMART_DRAFT_TENANT_READ", flag)
		if rows, err := Smart.Drafts(7, ""); err != nil || len(rows) != 1 || rows[0].ID != row.ID {
			t.Fatalf("default-off legacy read changed: %+v, %v", rows, err)
		}
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		if rows, total, err := Smart.DraftPage(7, "", &page); err != nil || len(rows) != 1 || total != 1 {
			t.Fatalf("default-off legacy page changed: %+v, %d, %v", rows, total, err)
		}
	}
	for _, flag := range []string{"true", " TrUe "} {
		t.Setenv("MAA_SMART_DRAFT_TENANT_READ", flag)
		if rows, err := Smart.Drafts(7, ""); err == nil || rows != nil {
			t.Errorf("enabled tenant read must reject SQLite without fallback: %+v, %v", rows, err)
		}
		page := commonRequest.PageInfo{Page: 1, PageSize: 10}
		if rows, total, err := Smart.DraftPage(7, "", &page); err == nil || rows != nil || total != 0 {
			t.Errorf("enabled tenant page must reject SQLite without partial data: %+v, %d, %v", rows, total, err)
		}
	}
}
