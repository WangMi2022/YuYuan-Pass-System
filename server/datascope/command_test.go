package datascope

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/WangMi2022/mit-assets-admin/server/config"
	"github.com/jackc/pgx/v5"
)

func TestPostgresDSNPreservesEmptyAndQuotedPassword(t *testing.T) {
	for _, password := range []string{"", `fixture's quoted \ password`} {
		pg := config.Pgsql{GeneralDB: config.GeneralDB{
			Path: "127.0.0.1", Port: "5432", Username: "fixture", Dbname: "maa_datascope_test", Password: password, Config: "sslmode=disable",
		}}
		parsed, err := pgx.ParseConfig(postgresDSN(pg))
		if err != nil || parsed.Password != password || parsed.Database != pg.Dbname || parsed.User != pg.Username {
			t.Fatal("invalid PostgreSQL connection fields from runtime configuration")
		}
	}
}

func TestCommandRejectsUnconfirmedBootstrapBeforeOpeningConfig(t *testing.T) {
	var output bytes.Buffer
	for _, args := range [][]string{
		{"bootstrap", "--config", "missing-fixture.yaml", "--expect-db", "maa_datascope_test"},
		{"bootstrap", "--config", "missing-fixture.yaml", "--confirm-bootstrap"},
	} {
		if err := Run(context.Background(), args, &output); !errors.Is(err, ErrBootstrapConfirmation) {
			t.Fatalf("got %v, want the bootstrap confirmation error", err)
		}
	}
	if output.Len() != 0 {
		t.Fatal("must not output a report for a command that did not run")
	}
}

func TestCommandRedactsInvalidArguments(t *testing.T) {
	var output bytes.Buffer
	err := Run(context.Background(), []string{"--password=fixture-must-not-appear"}, &output)
	if err == nil || strings.Contains(err.Error()+output.String(), "fixture-must-not-appear") {
		t.Fatalf("expected a generic argument error without echoing user input: %v", err)
	}
}

func TestCommandRejectsUnconfirmedScheduleExpansionBeforeOpeningConfig(t *testing.T) {
	for _, flags := range [][]string{
		{"--expect-db", "maa_datascope_test"},
		{"--confirm-schedule-expand"},
		{"--expect-db", "maa_datascope_test", "--confirm-bootstrap"},
		{"--expect-db", "maa_datascope_test", "--confirm-schedule-expand", "--confirm-bootstrap=false"},
	} {
		var output bytes.Buffer
		args := append([]string{"expand-schedule", "--config", "missing-fixture.yaml"}, flags...)
		if err := Run(context.Background(), args, &output); !errors.Is(err, ErrScheduleExpansionConfirmation) || output.Len() != 0 {
			t.Fatalf("expected separate schedule confirmation before opening config, got %v and %q", err, output.String())
		}
	}
}

func TestCommandBackfillRequiresExplicitTargetAndBoundBeforeOpeningConfig(t *testing.T) {
	for _, tc := range []struct {
		flags []string
		want  error
	}{
		{[]string{"--expect-db", "maa_datascope_test", "--confirm-schedule-backfill", "--batch-size", "1"}, ErrScheduleBackfillConfirmation},
		{[]string{"--expect-schema", "fixture", "--confirm-schedule-backfill", "--batch-size", "1"}, ErrScheduleBackfillConfirmation},
		{[]string{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--batch-size", "1"}, ErrScheduleBackfillConfirmation},
		{[]string{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-schedule-backfill", "--confirm-schedule-expand=false", "--batch-size", "1"}, ErrScheduleBackfillConfirmation},
		{[]string{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-schedule-backfill"}, ErrScheduleBackfillBatch},
		{[]string{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-schedule-backfill", "--batch-size", "501"}, ErrScheduleBackfillBatch},
	} {
		var output bytes.Buffer
		args := append([]string{"backfill-schedule", "--config", "missing-fixture.yaml"}, tc.flags...)
		if err := Run(context.Background(), args, &output); !errors.Is(err, tc.want) || output.Len() != 0 {
			t.Fatalf("want %v before opening config, got %v and %q", tc.want, err, output.String())
		}
	}
}

func TestModuleFlagOnlySupportsReadOnlyBusinessPlan(t *testing.T) {
	for _, args := range [][]string{
		{"plan", "--config", "missing-fixture.yaml", "--module", "fixture-must-not-appear"},
		{"plan", "--config", "missing-fixture.yaml", "--module="},
		{"bootstrap", "--config", "missing-fixture.yaml", "--expect-db", "maa_datascope_test", "--confirm-bootstrap", "--module", "schedule"},
		{"bootstrap", "--config", "missing-fixture.yaml", "--expect-db", "maa_datascope_test", "--confirm-bootstrap", "--module="},
	} {
		var output bytes.Buffer
		err := Run(context.Background(), args, &output)
		if err == nil || !strings.Contains(err.Error(), "--module schedule") || strings.Contains(err.Error(), "fixture-must-not-appear") || output.Len() != 0 {
			t.Fatalf("expected module validation before opening config, got %v and %q", err, output.String())
		}
	}
}

func TestSmartDraftPlanArgumentsAreReadOnlyAndModuleSpecific(t *testing.T) {
	for _, mode := range []string{"bootstrap", "expand-schedule", "backfill-schedule"} {
		t.Run(mode, func(t *testing.T) {
			var output bytes.Buffer
			err := Run(context.Background(), []string{mode, "--module", "smart-draft", "--config", "missing-fixture.yaml"}, &output)
			if err == nil || !strings.Contains(err.Error(), "--module smart-draft") || output.Len() != 0 {
				t.Fatalf("expected module validation before config: %v, %q", err, output.String())
			}
		})
	}
	for _, flag := range []string{
		"--schedule-evidence=", "--observe-schedule-scope", "--observe-schedule-scope=false",
		"--confirm-bootstrap", "--confirm-bootstrap=false", "--expect-db=",
		"--confirm-schedule-expand", "--confirm-schedule-expand=false",
		"--confirm-schedule-backfill", "--confirm-schedule-backfill=false", "--expect-schema=", "--batch-size=0",
	} {
		t.Run(flag, func(t *testing.T) {
			var output bytes.Buffer
			err := Run(context.Background(), []string{"plan", "--module", "smart-draft", "--config", "missing-fixture.yaml", flag}, &output)
			if err == nil || strings.Contains(err.Error(), "读取指定的配置文件失败") || output.Len() != 0 {
				t.Fatalf("expected argument validation before config: %v, %q", err, output.String())
			}
		})
	}
	for _, prefix := range [][]string{nil, {"plan"}} {
		var output bytes.Buffer
		args := append(append([]string{}, prefix...), "--module", "smart-draft", "--config", "missing-fixture.yaml")
		err := Run(context.Background(), args, &output)
		if err == nil || err.Error() != "读取指定的配置文件失败" || output.Len() != 0 {
			t.Fatalf("valid smart draft plan must reach config loading: %v, %q", err, output.String())
		}
	}
}

func TestScheduleScopeObservationOnlySupportsReadOnlySchedulePlan(t *testing.T) {
	for _, mode := range []string{"plan", "bootstrap", "expand-schedule", "backfill-schedule"} {
		for _, option := range []string{"--observe-schedule-scope", "--observe-schedule-scope=false"} {
			var output bytes.Buffer
			err := Run(context.Background(), []string{mode, "--config", "missing-fixture.yaml", option}, &output)
			if err == nil || !strings.Contains(err.Error(), "--observe-schedule-scope 仅适用于 plan --module schedule") || output.Len() != 0 {
				t.Fatalf("expected observation option validation before config for %s %s: %v", mode, option, err)
			}
		}
	}
}
