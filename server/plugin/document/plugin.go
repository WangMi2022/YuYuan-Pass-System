package document

import (
	"context"

	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/initialize"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/document/service"
	interfaces "github.com/WangMi2022/mit-assets-admin/server/utils/plugin/v2"
	"github.com/gin-gonic/gin"
)

var _ interfaces.Plugin = (*plugin)(nil)

var Plugin = new(plugin)

type plugin struct{}

func init() { interfaces.Register(Plugin) }

func (p *plugin) Register(engine *gin.Engine) {
	ctx := context.Background()
	initialize.Api(ctx)
	initialize.Menu(ctx)
	migrationErr := initialize.Gorm(ctx)
	initialize.Permission(ctx)
	initialize.Router(engine)
	if migrationErr == nil {
		service.StartFileCleanupWorker(ctx)
	}
}
