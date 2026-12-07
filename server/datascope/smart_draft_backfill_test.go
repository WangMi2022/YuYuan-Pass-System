package datascope

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmartDraftBackfillArgumentGates(t *testing.T) {
	base := []string{"backfill-smart-draft", "--config", "/private-fixture/missing.yaml", "--expect-db", "maa_datascope_test", "--expect-schema", "scope_draft_backfill", "--confirm-smart-draft-backfill"}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"batch required", nil, "--batch-size"},
		{"zero batch", []string{"--batch-size=0"}, "--batch-size"},
		{"negative batch", []string{"--batch-size=-1"}, "--batch-size"},
		{"over cap", []string{"--batch-size=501"}, "--batch-size"},
		{"evidence required", []string{"--batch-size=1"}, "--smart-draft-evidence"},
		{"empty evidence", []string{"--batch-size=1", "--smart-draft-evidence="}, "--smart-draft-evidence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(context.Background(), append(append([]string{}, base...), tc.args...), &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-fixture") || strings.Contains(err.Error(), "读取指定") || out.Len() != 0 {
				t.Fatalf("want %s before config and no output: %q, %v", tc.want, out.String(), err)
			}
		})
	}
	for _, flag := range []string{"--confirm-bootstrap=false", "--confirm-schedule-expand=false", "--confirm-schedule-backfill=false", "--confirm-smart-draft-expand=false", "--module=", "--module=smart-draft", "--schedule-evidence=", "--observe-schedule-scope=false", "--confirm-smart-draft-backfill=false"} {
		t.Run("reject mixed "+flag, func(t *testing.T) {
			var out bytes.Buffer
			args := append(append([]string{}, base...), "--batch-size=1", "--smart-draft-evidence=/private-fixture/history.csv", flag)
			err := Run(context.Background(), args, &out)
			if err == nil || strings.Contains(err.Error(), "读取指定") || strings.Contains(err.Error(), "证据文件无效") || strings.Contains(err.Error(), "private-fixture") || out.Len() != 0 {
				t.Fatalf("must reject mixed flag before file reads: %q, %v", out.String(), err)
			}
		})
	}
	for _, mode := range []string{"plan", "bootstrap", "expand-schedule", "expand-smart-draft", "backfill-schedule"} {
		t.Run("confirmation isolated from "+mode, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(context.Background(), []string{mode, "--config", "/private-fixture/missing.yaml", "--confirm-smart-draft-backfill=false"}, &out)
			if err == nil || strings.Contains(err.Error(), "读取指定") || out.Len() != 0 {
				t.Fatalf("must reject foreign confirmation before config: %q, %v", out.String(), err)
			}
		})
	}
}
func TestSmartDraftBackfillRequiredTargetAndConfirmation(t *testing.T) {
	base := []string{"backfill-smart-draft", "--config", "/private-fixture/missing.yaml", "--batch-size=1", "--smart-draft-evidence=/private-fixture/history.csv"}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"database missing", []string{"--expect-schema=scope_draft_backfill", "--confirm-smart-draft-backfill"}},
		{"database blank", []string{"--expect-db= ", "--expect-schema=scope_draft_backfill", "--confirm-smart-draft-backfill"}},
		{"schema missing", []string{"--expect-db=maa_datascope_test", "--confirm-smart-draft-backfill"}},
		{"schema blank", []string{"--expect-db=maa_datascope_test", "--expect-schema= ", "--confirm-smart-draft-backfill"}},
		{"confirmation missing", []string{"--expect-db=maa_datascope_test", "--expect-schema=scope_draft_backfill"}},
		{"confirmation false", []string{"--expect-db=maa_datascope_test", "--expect-schema=scope_draft_backfill", "--confirm-smart-draft-backfill=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(context.Background(), append(append([]string{}, base...), tc.args...), &out)
			if !errors.Is(err, ErrSmartDraftBackfillConfirmation) || strings.Contains(err.Error(), "private-fixture") || out.Len() != 0 {
				t.Fatalf("expected independent confirmation gate before evidence/config: %q, %v", out.String(), err)
			}
		})
	}
}

func TestSmartDraftBackfillEvidenceBeforeConfig(t *testing.T) {
	var valid strings.Builder
	valid.WriteString("database,schema,draft_id,user_id,tenant_id\n")
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&valid, "maa_datascope_test,scope_draft_backfill,%d,1,1\n", i)
	}
	for _, tc := range []struct {
		name, content string
		valid         bool
	}{
		{"valid upper bound", valid.String(), true},
		{"invalid header", "private-fixture,payload,secret\n", false},
		{"duplicate draft", "database,schema,draft_id,user_id,tenant_id\nmaa_datascope_test,scope_draft_backfill,10,1,1\nmaa_datascope_test,scope_draft_backfill,10,2,1\n", false},
		{"over row bound", valid.String() + "maa_datascope_test,scope_draft_backfill,501,1,1\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "private-fixture-history.csv")
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := Run(context.Background(), []string{"backfill-smart-draft", "--config", "/private-fixture/missing.yaml", "--expect-db=maa_datascope_test", "--expect-schema=scope_draft_backfill", "--confirm-smart-draft-backfill", "--batch-size=500", "--smart-draft-evidence", path}, &out)
			if err == nil || strings.Contains(err.Error(), "private-fixture") || out.Len() != 0 {
				t.Fatalf("evidence gate leaked input/output: %q, %v", out.String(), err)
			}
			if tc.valid {
				if err.Error() != "读取指定的配置文件失败" {
					t.Fatalf("valid complete arguments must reach config: %v", err)
				}
			} else if !errors.Is(err, ErrInvalidSmartDraftEvidence) {
				t.Fatalf("expected evidence gate before config: %v", err)
			}
		})
	}
}

func TestSmartDraftBackfillHelp(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"backfill-smart-draft", "--help"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"server data-scope backfill-smart-draft", "--smart-draft-evidence <CSV> --confirm-smart-draft-backfill", "backfill-smart-draft："} {
		if !strings.Contains(out.String(), fragment) {
			t.Errorf("help missing %q", fragment)
		}
	}
}

func TestSmartDraftBackfillConfirmationBeforeConfig(t *testing.T) {
	var out bytes.Buffer
	err := Run(context.Background(), []string{"backfill-smart-draft", "--config", "/private-fixture/missing.yaml"}, &out)
	if err == nil || !strings.Contains(err.Error(), "--confirm-smart-draft-backfill") || strings.Contains(err.Error(), "private-fixture") || out.Len() != 0 {
		t.Fatalf("want independent confirmation gate before config with no output: %q, %v", out.String(), err)
	}
}
