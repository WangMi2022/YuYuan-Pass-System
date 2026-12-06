package datascope

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/config"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/spf13/viper"
)

var (
	ErrBootstrapConfirmation         = errors.New("写入必须同时指定 --expect-db 和 --confirm-bootstrap")
	ErrScheduleExpansionConfirmation = errors.New("日程扩展必须同时指定 --expect-db 和 --confirm-schedule-expand")
)

const usage = `用法：
  server data-scope [plan] --config <配置路径> [--module schedule]
  server data-scope bootstrap --config <配置路径> --expect-db <数据库名> --confirm-bootstrap
  server data-scope expand-schedule --config <配置路径> --expect-db <数据库名> --confirm-schedule-expand

plan：只读统计 PostgreSQL 组织归属情况（默认）；--module schedule 追加个人日程及提醒的归属预检。
bootstrap：初始化单组织旧库的默认租户、根部门和账号归属，不改变读取权限。
expand-schedule：只扩展日程和提醒的可空租户归属结构，不回填或改变查询。
`

// Run is invoked in place of normal server initialization. It opens only the
// explicitly supplied database configuration; no router, timer, or AutoMigrate
// is started, and connection errors never echo a DSN.
func Run(ctx context.Context, args []string, out io.Writer) error {
	mode := "plan"
	if len(args) != 0 {
		switch args[0] {
		case "plan", "bootstrap", "expand-schedule":
			mode, args = args[0], args[1:]
		}
	}
	flags := flag.NewFlagSet("data-scope", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "runtime config path")
	expected := flags.String("expect-db", "", "expected PostgreSQL database")
	confirm := flags.Bool("confirm-bootstrap", false, "acknowledge organization writes")
	confirmSchedule := flags.Bool("confirm-schedule-expand", false, "acknowledge schedule schema expansion")
	module := flags.String("module", "", "optional read-only business module")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(out, usage)
		return err
	} else if err != nil || flags.NArg() != 0 {
		return errors.New("数据归属命令参数无效，请使用 data-scope --help")
	}
	seen := make(map[string]bool)
	flags.Visit(func(arg *flag.Flag) { seen[arg.Name] = true })
	if seen["module"] && (mode != "plan" || *module != "schedule") {
		return errors.New("--module schedule 仅适用于只读 plan")
	}
	switch mode {
	case "bootstrap":
		if strings.TrimSpace(*expected) == "" || !*confirm || seen["confirm-schedule-expand"] {
			return ErrBootstrapConfirmation
		}
	case "expand-schedule":
		if strings.TrimSpace(*expected) == "" || !*confirmSchedule || seen["confirm-bootstrap"] {
			return ErrScheduleExpansionConfirmation
		}
	case "plan":
		if *expected != "" || *confirm || seen["confirm-schedule-expand"] {
			return errors.New("写入确认参数不适用于只读 plan")
		}
	}
	if strings.TrimSpace(*path) == "" {
		return errors.New("需要通过 --config 指定配置文件")
	}
	reader := viper.New()
	reader.SetConfigType("yaml")
	reader.SetConfigFile(*path)
	if err := reader.ReadInConfig(); err != nil {
		return errors.New("读取指定的配置文件失败")
	}
	if reader.GetString("system.db-type") != "pgsql" {
		return errors.New("组织归属迁移命令当前仅支持 PostgreSQL (pgsql)")
	}
	var pg config.Pgsql
	if err := reader.UnmarshalKey("pgsql", &pg); err != nil || pg.Dbname == "" || pg.Path == "" || pg.Username == "" {
		return errors.New("PostgreSQL 配置不完整")
	}
	db, err := sql.Open("pgx", postgresDSN(pg))
	if err != nil {
		return errors.New("打开配置的 PostgreSQL 连接失败")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var result any
	switch mode {
	case "bootstrap":
		result, err = Bootstrap(ctx, db, *expected)
	case "expand-schedule":
		result, err = ExpandSchedule(ctx, db, *expected)
	case "plan":
		result, err = inspectPlan(ctx, db, *module == "schedule")
	}
	if err != nil {
		if errors.Is(err, ErrDatabaseMismatch) || errors.Is(err, ErrUnsafeBootstrap) || errors.Is(err, ErrUnsafeScheduleExpansion) ||
			errors.Is(err, ErrUninitializedDatabase) || errors.Is(err, ErrMigrationBusy) {
			return err
		}
		if ctx.Err() != nil {
			return errors.New("组织归属命令超时或已取消")
		}
		var postgresError *pgconn.PgError
		if errors.As(err, &postgresError) {
			return fmt.Errorf("组织归属命令失败（SQLSTATE %s）", postgresError.Code)
		}
		return errors.New("组织归属命令执行失败，请检查数据库连接及权限")
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

// Keep blank passwords and other values literal in the libpq connection
// string. In particular an unquoted empty value can swallow the next option.
func postgresDSN(pg config.Pgsql) string {
	escape := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	quote := func(value string) string { return "'" + escape.Replace(value) + "'" }
	dsn := "host=" + quote(pg.Path) + " user=" + quote(pg.Username) +
		" dbname=" + quote(pg.Dbname) + " password=" + quote(pg.Password)
	if pg.Port != "" {
		dsn += " port=" + quote(pg.Port)
	}
	return dsn + " " + pg.Config
}
