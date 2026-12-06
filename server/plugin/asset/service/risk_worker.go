package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/asset/model"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

var riskWorkerOnce sync.Once

func (s *riskService) StartWorker() {
	riskWorkerOnce.Do(func() {
		if global.MAA_Timer == nil {
			global.MAA_LOG.Warn("定时任务服务不可用，跳过资产风险扫描任务")
			return
		}
		run := func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			resumeRunID, err := s.recoverableScanRun(ctx, time.Now())
			if err != nil {
				if !errors.Is(err, errRiskScanActive) {
					global.MAA_LOG.Error("读取可恢复资产风险扫描失败", zap.Error(err))
				}
				return
			}
			if _, err := s.StartScan(model.RiskScanTriggerScheduled, 0, "系统定时任务", resumeRunID); err != nil && !errors.Is(err, errRiskScanActive) {
				global.MAA_LOG.Error("启动资产风险定时扫描失败", zap.Error(err))
			}
		}
		if _, err := global.MAA_Timer.AddTaskByFunc(
			"AssetRiskDailyScan", "15 2 * * *", run, "每日资产风险扫描",
		); err != nil {
			global.MAA_LOG.Error("注册资产风险定时任务失败", zap.Error(err))
			return
		}
		go run()
	})
}

func (s *riskService) recoverableScanRun(ctx context.Context, now time.Time) (uint, error) {
	// Scan preparation accepts only the newest run, even if an older run failed.
	var latest model.AssetRiskScanRun
	err := global.MAA_DB.WithContext(ctx).Order("started_at DESC, id DESC").First(&latest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if latest.Status == model.RiskScanStatusRunning && !latest.HeartbeatAt.Before(now.Add(-riskScanHeartbeatTimeout)) {
		return 0, errRiskScanActive
	}
	if latest.ResumeCount < 3 && (latest.Status == model.RiskScanStatusFailed || latest.Status == model.RiskScanStatusRunning) {
		return latest.ID, nil
	}
	return 0, nil
}
