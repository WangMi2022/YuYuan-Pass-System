package initialize

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// databaseReadiness distinguishes a listening process from a usable database
// connection without disclosing DSNs or driver errors on the public route.
func databaseReadiness(database func() *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		db := database()
		if db != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancel()
			pool, err := db.DB()
			if err == nil && pool.PingContext(ctx) == nil {
				c.JSON(http.StatusOK, "ok")
				return
			}
		}
		c.JSON(http.StatusServiceUnavailable, "not ready")
	}
}
