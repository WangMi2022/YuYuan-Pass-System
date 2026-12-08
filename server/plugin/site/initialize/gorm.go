package initialize

import (
	"context"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/site/model"
	"go.uber.org/zap"
)

func Gorm(ctx context.Context) {
	if global.SkipStartupMigrations {
		return
	}
	if err := global.MAA_DB.WithContext(ctx).AutoMigrate(&model.SiteBookmark{}); err != nil {
		global.MAA_LOG.Error("站点管理数据表迁移失败", zap.Error(err))
	}
}
