package initialize

import (
	"context"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/systemsetting/model"
	"go.uber.org/zap"
)

func Gorm(ctx context.Context) {
	if global.SkipStartupMigrations {
		return
	}
	if err := global.MAA_DB.WithContext(ctx).AutoMigrate(&model.LoginBackground{}, &model.LoginLogo{}); err != nil {
		global.MAA_LOG.Error("系统设置数据表迁移失败", zap.Error(err))
	}
}
