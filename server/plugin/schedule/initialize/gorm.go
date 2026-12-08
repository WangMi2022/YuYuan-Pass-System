package initialize

import (
	"context"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	"go.uber.org/zap"
)

func Gorm(ctx context.Context) {
	if global.SkipStartupMigrations {
		return
	}
	if err := global.MAA_DB.WithContext(ctx).AutoMigrate(
		&model.WorkSchedule{},
		&model.WorkScheduleNotification{},
	); err != nil {
		global.MAA_LOG.Error("工作日历数据表迁移失败", zap.Error(err))
	}
}
