package initialize

import (
	"context"
	"fmt"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/announcement/model"
	"github.com/pkg/errors"
	"go.uber.org/zap"
)

func Gorm(ctx context.Context) {
	if global.SkipStartupMigrations {
		return
	}
	err := global.MAA_DB.WithContext(ctx).AutoMigrate(
		new(model.Info),
		new(model.Read),
	)
	if err != nil {
		err = errors.Wrap(err, "注册表失败!")
		zap.L().Error(fmt.Sprintf("%+v", err))
	}
}
