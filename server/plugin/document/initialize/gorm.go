package initialize

import (
	"context"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/model"
	"go.uber.org/zap"
)

func Gorm(ctx context.Context) error {
	if global.SkipStartupMigrations {
		return nil
	}
	err := global.MAA_DB.WithContext(ctx).AutoMigrate(&model.Document{}, &model.FileCleanupJob{})
	if err != nil && global.MAA_LOG != nil {
		global.MAA_LOG.Error("文档模块数据表迁移失败", zap.Error(err))
	}
	return err
}
