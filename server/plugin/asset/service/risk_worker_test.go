package service

import (
	"errors"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/plugin/asset/model"
)

func TestScheduledRiskScanStartsNewRunAfterNewerSuccess(t *testing.T) {
	db := setupRiskTestDB(t)
	startedAt := time.Date(2026, time.September, 7, 2, 15, 0, 0, time.UTC)
	// Tied start times also exercise the ID tie-break used by scan preparation.
	failed := model.AssetRiskScanRun{TriggerType: model.RiskScanTriggerScheduled, Status: model.RiskScanStatusFailed, StartedAt: startedAt, HeartbeatAt: startedAt}
	latest := model.AssetRiskScanRun{TriggerType: model.RiskScanTriggerManual, Status: model.RiskScanStatusSuccess, StartedAt: startedAt, HeartbeatAt: startedAt}
	for _, run := range []*model.AssetRiskScanRun{&failed, &latest} {
		if err := db.Create(run).Error; err != nil {
			t.Fatal(err)
		}
	}
	resumeID, err := Risk.recoverableScanRun(t.Context(), startedAt.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	next, err := Risk.prepareScanRun(model.RiskScanTriggerScheduled, 0, "系统定时任务", resumeID)
	if err != nil || next.ID <= latest.ID || next.ResumeCount != 0 || next.Status != model.RiskScanStatusRunning {
		t.Fatalf("scheduled run after newer success = %+v, %v (selected resume ID %d)", next, err, resumeID)
	}
}

func TestScheduledRiskScanRecoveryUsesLatestRunAndFreshness(t *testing.T) {
	now := time.Date(2026, time.September, 8, 2, 15, 0, 0, time.UTC)
	for _, tt := range []struct {
		name, status string
		age          time.Duration
		resumes      int
		wantResume   bool
		wantErr      error
	}{
		{name: "no scan"},
		{name: "latest failed", status: model.RiskScanStatusFailed, age: time.Hour, resumes: 2, wantResume: true},
		{name: "latest failed at limit", status: model.RiskScanStatusFailed, age: time.Hour, resumes: 3},
		{name: "latest running heartbeat timed out", status: model.RiskScanStatusRunning, age: 16 * time.Minute, wantResume: true},
		{name: "latest running at limit", status: model.RiskScanStatusRunning, age: 16 * time.Minute, resumes: 3},
		{name: "latest running heartbeat at boundary", status: model.RiskScanStatusRunning, age: 15 * time.Minute, wantErr: errRiskScanActive},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := setupRiskTestDB(t)
			var wantID uint
			if tt.status != "" {
				run := model.AssetRiskScanRun{
					TriggerType: model.RiskScanTriggerScheduled, Status: tt.status,
					StartedAt: now.Add(-time.Hour), HeartbeatAt: now.Add(-tt.age), ResumeCount: tt.resumes,
				}
				if err := db.Create(&run).Error; err != nil {
					t.Fatal(err)
				}
				if tt.wantResume {
					wantID = run.ID
				}
			}
			if id, err := Risk.recoverableScanRun(t.Context(), now); id != wantID || !errors.Is(err, tt.wantErr) {
				t.Fatalf("resume = (%d, %v), want (%d, %v)", id, err, wantID, tt.wantErr)
			}
		})
	}
}
