package initialize

import (
	"context"

	"github.com/WangMi2022/mit-assets-admin/server/ai"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"go.uber.org/zap"
)

func Gorm(ctx context.Context) {
	if global.SkipStartupMigrations {
		return
	}
	if err := global.MAA_DB.WithContext(ctx).AutoMigrate(&ai.ModelInvocation{}, &ai.UsageQuota{}, &ai.PromptTemplate{}); err != nil {
		global.MAA_LOG.Error("AI Gateway 数据表迁移失败", zap.Error(err))
	}
}
