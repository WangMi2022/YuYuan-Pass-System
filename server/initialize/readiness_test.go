package initialize

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestReadinessRequiresLiveDatabase(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}

	check := func(database *gorm.DB, want int, body string) {
		t.Helper()
		router := gin.New()
		router.GET("/ready", databaseReadiness(func() *gorm.DB { return database }))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
		if rec.Code != want || rec.Body.String() != body || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET /ready => %d %s (Cache-Control %q), want %d %s and no-store", rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control"), want, body)
		}
	}
	check(nil, http.StatusServiceUnavailable, `"not ready"`)
	check(db, http.StatusOK, `"ok"`)
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	check(db, http.StatusServiceUnavailable, `"not ready"`)
}
