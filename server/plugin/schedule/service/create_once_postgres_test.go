package service

import (
	"context"
	"database/sql"
	"testing"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	"gorm.io/gorm"
)

func verifyLegacyCreateOnce(t *testing.T, orm *gorm.DB, ctx context.Context, backendPID int) {
	t.Helper()
	tx := orm.WithContext(ctx).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	previous := global.MAA_DB
	global.MAA_DB = tx
	defer func() { global.MAA_DB = previous }()
	var pid int
	if err := tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil || pid != backendPID {
		t.Fatalf("retry connection changed: want %d, got %d, error %v", backendPID, pid, err)
	}
	payload := scheduleRequest.WorkScheduleUpsert{ClientKey: "retry-fixture", Title: "original", Date: "2030-01-03", Time: "09:15", Type: "announcement"}
	created, err := WorkSchedule.CreateOnce(ctx, 1, payload)
	if err != nil || created.ID == 0 {
		t.Fatalf("create once: %+v, %v", created, err)
	}
	payload.Title = "changed payload"
	retry, err := WorkSchedule.CreateOnce(ctx, 1, payload)
	if err != nil || retry.ID != created.ID || retry.Title != "original" || retry.Date != payload.Date {
		t.Fatalf("owned retry: %+v, %v", retry, err)
	}
	peer, err := WorkSchedule.CreateOnce(ctx, 2, payload)
	if err != nil || peer.ID == 0 || peer.ID == created.ID || peer.Title != payload.Title {
		t.Fatalf("peer key: %+v, %v", peer, err)
	}
	var count int64
	if err := tx.Model(&model.WorkSchedule{}).Where("client_key = ?", payload.ClientKey).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("two users must have one record each: %d, %v", count, err)
	}
	// Keep the strict insert last: its real PostgreSQL uniqueness error aborts
	// this rollback-only transaction when TranslateError is left disabled.
	if _, err := WorkSchedule.Create(ctx, 1, payload); err == nil {
		t.Fatal("ordinary Create silently reused a duplicate key")
	}
}

func verifyTenantCreateOnce(t *testing.T, orm *gorm.DB, ctx context.Context) {
	t.Helper()
	for _, tc := range []struct {
		name     string
		mutation string
		wantErr  bool
	}{
		{name: "verified tenant reuses its own row"},
		{name: "unverified primary membership", mutation: "DELETE FROM sys_user_departments WHERE user_id = 7", wantErr: true},
		{name: "disabled account", mutation: "UPDATE sys_users SET enable = 2 WHERE id = 7", wantErr: true},
		{name: "deleted account", mutation: "UPDATE sys_users SET deleted_at = CURRENT_TIMESTAMP WHERE id = 7", wantErr: true},
		{name: "historical tenant remains unknown", mutation: "UPDATE work_schedules SET tenant_id = NULL WHERE client_key = 'tenant-retry-fixture'", wantErr: true},
		// Synthesize pre-existing corruption with fixture-only trigger suspension;
		// the real retry must see fully enabled constraints and still deny it.
		{name: "mismatched stored tenant", mutation: `ALTER TABLE work_schedules DISABLE TRIGGER ALL;
			UPDATE work_schedules SET tenant_id = 1 WHERE client_key = 'tenant-retry-fixture';
			ALTER TABLE work_schedules ENABLE TRIGGER ALL`, wantErr: true},
		{name: "deleted schedule stays deleted", mutation: "UPDATE work_schedules SET deleted_at = CURRENT_TIMESTAMP WHERE client_key = 'tenant-retry-fixture'", wantErr: true},
		{name: "partial expansion is checked before reuse", mutation: "ALTER TABLE work_schedule_notifications DISABLE TRIGGER ALL", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(scheduleTenantDualWriteEnv, "true")
			tx := orm.WithContext(ctx).Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			previous := global.MAA_DB
			global.MAA_DB = tx
			defer func() { global.MAA_DB = previous }()
			payload := scheduleRequest.WorkScheduleUpsert{ClientKey: "tenant-retry-fixture", Title: "original", Date: "2030-01-03", Time: "09:15", Type: "announcement"}
			created, err := WorkSchedule.CreateOnce(ctx, 7, payload)
			if err != nil || created.ID == 0 {
				t.Fatalf("create tenant schedule: %+v, %v", created, err)
			}
			if tc.mutation != "" {
				if err := tx.Exec(tc.mutation).Error; err != nil {
					t.Fatal(err)
				}
			}
			payload.Title = "attempted overwrite"
			retry, err := WorkSchedule.CreateOnce(ctx, 7, payload)
			if tc.wantErr {
				if err == nil || retry.ID != 0 {
					t.Fatalf("unavailable schedule accepted: %+v, %v", retry, err)
				}
			} else if err != nil || retry.ID != created.ID || retry.Title != "original" {
				t.Fatalf("valid tenant retry changed original: %+v, %v", retry, err)
			}
			var row struct {
				Count   int64
				Tenant  sql.NullInt64
				Title   string
				Deleted bool
			}
			if err := tx.Raw(`SELECT count(*) OVER () AS count, tenant_id AS tenant, title, deleted_at IS NOT NULL AS deleted
				FROM work_schedules WHERE user_id = 7 AND client_key = ?`, payload.ClientKey).Scan(&row).Error; err != nil {
				t.Fatal(err)
			}
			wantTenant := sql.NullInt64{Int64: 20, Valid: true}
			if tc.name == "historical tenant remains unknown" {
				wantTenant = sql.NullInt64{}
			} else if tc.name == "mismatched stored tenant" {
				wantTenant.Int64 = 1
			}
			if row.Count != 1 || row.Tenant != wantTenant || row.Title != "original" || row.Deleted != (tc.name == "deleted schedule stays deleted") {
				t.Fatalf("retry changed stored ownership or content: %+v", row)
			}
		})
	}
}
