package core_test

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WangMi2022/mit-assets-admin/server/core"
	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/initialize"
	aioperations "github.com/WangMi2022/mit-assets-admin/server/plugin/aioperations/initialize"
	announcement "github.com/WangMi2022/mit-assets-admin/server/plugin/announcement/initialize"
	asset "github.com/WangMi2022/mit-assets-admin/server/plugin/asset/initialize"
	auto "github.com/WangMi2022/mit-assets-admin/server/plugin/auto/initialize"
	document "github.com/WangMi2022/mit-assets-admin/server/plugin/document/initialize"
	invoice "github.com/WangMi2022/mit-assets-admin/server/plugin/invoice/initialize"
	schedule "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/initialize"
	site "github.com/WangMi2022/mit-assets-admin/server/plugin/site/initialize"
	smart "github.com/WangMi2022/mit-assets-admin/server/plugin/smart/initialize"
	systemsetting "github.com/WangMi2022/mit-assets-admin/server/plugin/systemsetting/initialize"
	"go.uber.org/zap"
)

func TestSkipStartupMigrations(t *testing.T) {
	// Use a fresh process for the startup flags and the Casbin singleton.
	const configEnv = "MAA_TEST_STARTUP_GUARD_CONFIG"
	configPath := os.Getenv(configEnv)
	if configPath == "" {
		dir := t.TempDir()
		configPath = filepath.Join(dir, "server.yaml")
		config := fmt.Sprintf(`system:
  db-type: sqlite
  disable-auto-migrate: false
sqlite:
  path: %q
  db-name: startup-guard
jwt:
  expires-time: 1h
  buffer-time: 5m
`, dir)
		if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSkipStartupMigrations$")
		cmd.Env = append(os.Environ(), configEnv+"="+configPath)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("startup guard subprocess: %v\n%s", err, output)
		}
		return
	}

	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	os.Args = []string{os.Args[0], "-c", configPath, "-skip-startup-migrations"}
	global.MAA_VP = core.Viper()
	global.MAA_LOG = zap.NewNop()

	// These hooks must return before accessing a database at all.
	initialize.RegisterTables()
	ctx := t.Context()
	aioperations.Gorm(ctx)
	announcement.Gorm(ctx)
	asset.Gorm(ctx)
	auto.Gorm(ctx)
	if err := document.Gorm(ctx); err != nil {
		t.Fatalf("guarded document initializer must let the cleanup worker start: %v", err)
	}
	invoice.Gorm(ctx)
	schedule.Gorm(ctx)
	site.Gorm(ctx)
	smart.Gorm(ctx)
	systemsetting.Gorm(ctx)

	// Reload opens the empty SQLite database, calls RegisterTables again,
	// and initializes the Casbin adapter. Neither should create tables.
	if err := initialize.Reload(); err != nil {
		t.Fatal(err)
	}
	if global.MAA_DB == nil {
		t.Fatal("reload did not open the SQLite database")
	}
	tables, err := global.MAA_DB.Migrator().GetTables()
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 0 {
		t.Fatalf("guarded reload created tables: %v", tables)
	}
}
