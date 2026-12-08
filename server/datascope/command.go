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
	ErrAnnouncementExpansionConfirmation = errors.New("公告扩展必须同时指定 --expect-db、--expect-schema 和 --confirm-announcement-expand")
	ErrBootstrapConfirmation             = errors.New("写入必须同时指定 --expect-db 和 --confirm-bootstrap")
	ErrScheduleExpansionConfirmation     = errors.New("日程扩展必须同时指定 --expect-db 和 --confirm-schedule-expand")
	ErrSmartDraftExpansionConfirmation   = errors.New("草稿扩展必须同时指定 --expect-db、--expect-schema 和 --confirm-smart-draft-expand")
	ErrScheduleBackfillConfirmation      = errors.New("日程回填必须同时指定 --expect-db、--expect-schema 和 --confirm-schedule-backfill")
)

const usage = `用法：
  server data-scope [plan] --config <配置路径> [--module schedule [--schedule-evidence <CSV>] [--observe-schedule-scope] | --module smart-draft [--smart-draft-evidence <CSV>] | --module announcement]
  server data-scope bootstrap --config <配置路径> --expect-db <数据库名> --confirm-bootstrap
  server data-scope expand-schedule --config <配置路径> --expect-db <数据库名> --confirm-schedule-expand
  server data-scope expand-announcement --config <配置路径> --expect-db <数据库名> --expect-schema <schema> --confirm-announcement-expand
  server data-scope expand-smart-draft --config <配置路径> --expect-db <数据库名> --expect-schema <schema> --confirm-smart-draft-expand
  server data-scope backfill-schedule --config <配置路径> --expect-db <数据库名> --expect-schema <schema> --batch-size <1–500> --schedule-evidence <CSV> --confirm-schedule-backfill
  server data-scope backfill-smart-draft --config <配置路径> --expect-db <数据库名> --expect-schema <schema> --batch-size <1–500> --smart-draft-evidence <CSV> --confirm-smart-draft-backfill

plan：只读统计 PostgreSQL 组织归属情况（默认）。
  --module schedule 追加个人日程及提醒的归属预检。
  --module announcement 追加公告发布者、阅读者与父公告当前关系预检，不证明历史归属。
  --module smart-draft 追加智能草稿当前所有者关系及历史证据回填预演，不证明历史租户。
  --observe-schedule-scope 额外统计拟议租户范围的过滤差异，不改变访问权限。
bootstrap：初始化单组织旧库的默认租户、根部门和账号归属，不改变读取权限。
expand-schedule：只扩展日程和提醒的可空租户归属结构，不回填或改变查询。
expand-announcement：只扩展公告及已读的可空归属、外键和索引，不回填或改变访问权限。
expand-smart-draft：只扩展草稿可空租户列、本人外键和查询索引，不回填或改变查询。
backfill-schedule：只填一批与已批准历史证据匹配的空租户归属，不改变读取权限。
backfill-smart-draft：只填一批当前所有者与独立历史证据均匹配的空租户草稿归属，不改变读取权限。
`

// Run is invoked in place of normal server initialization. It opens only the
// explicitly supplied database configuration; no router, timer, or AutoMigrate
// is started, and connection errors never echo a DSN.
func Run(ctx context.Context, args []string, out io.Writer) error {
	mode := "plan"
	if len(args) != 0 {
		switch args[0] {
		case "plan", "bootstrap", "expand-schedule", "expand-smart-draft", "expand-announcement", "backfill-schedule", "backfill-smart-draft":
			mode, args = args[0], args[1:]
		}
	}
	flags := flag.NewFlagSet("data-scope", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "runtime config path")
	expected := flags.String("expect-db", "", "expected PostgreSQL database")
	expectedSchema := flags.String("expect-schema", "", "expected PostgreSQL schema for protected writes")
	batchSize := flags.Int("batch-size", 0, "maximum number of rows in one protected backfill batch")
	confirm := flags.Bool("confirm-bootstrap", false, "acknowledge organization writes")
	confirmSchedule := flags.Bool("confirm-schedule-expand", false, "acknowledge schedule schema expansion")
	confirmAnnouncement := flags.Bool("confirm-announcement-expand", false, "acknowledge announcement schema expansion")
	confirmSmartDraft := flags.Bool("confirm-smart-draft-expand", false, "acknowledge smart draft schema expansion")
	confirmBackfill := flags.Bool("confirm-schedule-backfill", false, "acknowledge schedule ownership writes")
	confirmDraftBackfill := flags.Bool("confirm-smart-draft-backfill", false, "acknowledge smart draft ownership writes")
	module := flags.String("module", "", "optional read-only business module")
	evidencePath := flags.String("schedule-evidence", "", "approved historical schedule ownership CSV")
	draftEvidencePath := flags.String("smart-draft-evidence", "", "approved historical draft ownership CSV for rehearsal or protected backfill")
	observeScheduleScope := flags.Bool("observe-schedule-scope", false, "compare legacy and scoped schedule eligibility without changing access")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(out, usage)
		return err
	} else if err != nil || flags.NArg() != 0 {
		return errors.New("数据归属命令参数无效，请使用 data-scope --help")
	}
	seen := make(map[string]bool)
	flags.Visit(func(arg *flag.Flag) { seen[arg.Name] = true })
	if seen["confirm-announcement-expand"] && mode != "expand-announcement" {
		return errors.New("--confirm-announcement-expand 仅适用于 expand-announcement")
	}
	if mode == "expand-announcement" {
		for name := range seen {
			switch name {
			case "config", "expect-db", "expect-schema", "confirm-announcement-expand":
			default:
				return errors.New("公告扩展不接受其他命令参数")
			}
		}
		if strings.TrimSpace(*expected) == "" || strings.TrimSpace(*expectedSchema) == "" || !*confirmAnnouncement {
			return ErrAnnouncementExpansionConfirmation
		}
	}
	schedulePlan := mode == "plan" && *module == "schedule"
	smartDraftPlan := mode == "plan" && *module == "smart-draft"
	announcementPlan := mode == "plan" && *module == "announcement"
	if seen["module"] && !schedulePlan && !smartDraftPlan && !announcementPlan {
		return errors.New("--module schedule、--module smart-draft 或 --module announcement 仅适用于只读 plan")
	}
	if seen["smart-draft-evidence"] && !smartDraftPlan && mode != "backfill-smart-draft" {
		return errors.New("--smart-draft-evidence 仅适用于 plan --module smart-draft 或 backfill-smart-draft")
	}
	if seen["observe-schedule-scope"] && !schedulePlan {
		return errors.New("--observe-schedule-scope 仅适用于 plan --module schedule")
	}
	if seen["confirm-smart-draft-expand"] && mode != "expand-smart-draft" {
		return errors.New("--confirm-smart-draft-expand 仅适用于 expand-smart-draft")
	}
	if seen["confirm-smart-draft-backfill"] && mode != "backfill-smart-draft" {
		return errors.New("--confirm-smart-draft-backfill 仅适用于 backfill-smart-draft")
	}
	if seen["expect-schema"] && mode != "backfill-schedule" && mode != "expand-smart-draft" && mode != "expand-announcement" && mode != "backfill-smart-draft" {
		return errors.New("--expect-schema 仅适用于指定 schema 的结构扩展或回填")
	}
	if mode != "backfill-schedule" && seen["confirm-schedule-backfill"] {
		return errors.New("--confirm-schedule-backfill 仅适用于 backfill-schedule")
	}
	if mode != "backfill-schedule" && mode != "backfill-smart-draft" && seen["batch-size"] {
		return errors.New("--batch-size 仅适用于回填命令")
	}
	if seen["schedule-evidence"] && mode != "backfill-schedule" && !schedulePlan {
		return errors.New("--schedule-evidence 仅适用于 plan --module schedule 或 backfill-schedule")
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
	case "expand-smart-draft":
		if strings.TrimSpace(*expected) == "" || strings.TrimSpace(*expectedSchema) == "" || !*confirmSmartDraft || seen["confirm-bootstrap"] || seen["confirm-schedule-expand"] {
			return ErrSmartDraftExpansionConfirmation
		}
	case "backfill-smart-draft":
		if strings.TrimSpace(*expected) == "" || strings.TrimSpace(*expectedSchema) == "" || !*confirmDraftBackfill || seen["confirm-bootstrap"] || seen["confirm-schedule-expand"] {
			return ErrSmartDraftBackfillConfirmation
		}
		if *batchSize < 1 || *batchSize > maxSmartDraftBackfillBatch {
			return ErrSmartDraftBackfillBatch
		}
		if strings.TrimSpace(*draftEvidencePath) == "" {
			return ErrSmartDraftBackfillEvidenceRequired
		}
	case "backfill-schedule":
		if strings.TrimSpace(*expected) == "" || strings.TrimSpace(*expectedSchema) == "" || !*confirmBackfill || seen["confirm-bootstrap"] || seen["confirm-schedule-expand"] {
			return ErrScheduleBackfillConfirmation
		}
		if *batchSize < 1 || *batchSize > maxScheduleBackfillBatch {
			return ErrScheduleBackfillBatch
		}
		if strings.TrimSpace(*evidencePath) == "" {
			return ErrScheduleEvidenceRequired
		}
	case "plan":
		if seen["expect-db"] || seen["confirm-bootstrap"] || seen["confirm-schedule-expand"] {
			return errors.New("写入确认参数不适用于只读 plan")
		}
	}
	if strings.TrimSpace(*path) == "" {
		return errors.New("需要通过 --config 指定配置文件")
	}
	var evidence scheduleEvidence
	if seen["schedule-evidence"] {
		var err error
		evidence, err = loadScheduleEvidence(*evidencePath)
		if err != nil {
			return err
		}
	}
	var draftEvidence smartDraftEvidence
	if seen["smart-draft-evidence"] {
		var err error
		draftEvidence, err = loadSmartDraftEvidence(*draftEvidencePath)
		if err != nil {
			return err
		}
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
	case "expand-announcement":
		result, err = ExpandAnnouncement(ctx, db, *expected, *expectedSchema)
	case "expand-smart-draft":
		result, err = ExpandSmartDraft(ctx, db, *expected, *expectedSchema)
	case "backfill-schedule":
		result, err = backfillSchedule(ctx, db, *expected, *expectedSchema, *batchSize, evidence)
	case "backfill-smart-draft":
		result, err = backfillSmartDraft(ctx, db, *expected, *expectedSchema, *batchSize, draftEvidence)
	case "plan":
		options := planOptions{smartDraft: smartDraftPlan, smartDraftEvidence: draftEvidence, announcement: announcementPlan}
		if schedulePlan {
			options.schedule = &schedulePlanOptions{evidence: evidence, observeScope: *observeScheduleScope}
		}
		result, err = inspectPlan(ctx, db, options)
	}
	if err != nil {
		if errors.Is(err, ErrDatabaseMismatch) || errors.Is(err, ErrSchemaMismatch) || errors.Is(err, ErrUnsafeBootstrap) ||
			errors.Is(err, ErrUnsafeAnnouncementExpansion) || errors.Is(err, ErrUnsafeScheduleExpansion) || errors.Is(err, ErrUnsafeSmartDraftExpansion) || errors.Is(err, ErrUnsafeSmartDraftBackfill) || errors.Is(err, ErrUnsafeScheduleBackfill) || errors.Is(err, ErrScheduleEvidenceTarget) || errors.Is(err, ErrSmartDraftEvidenceTarget) ||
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
