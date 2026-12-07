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

func TestSmartDraftEvidenceOnlySupportsItsReadOnlyPlan(t *testing.T) {
	for _, prefix := range [][]string{
		{"plan"}, {"plan", "--module", "schedule"}, {"bootstrap"},
		{"expand-schedule"}, {"expand-smart-draft"}, {"backfill-schedule"},
	} {
		for _, flag := range []string{"--smart-draft-evidence=", "--smart-draft-evidence=private-fixture.csv"} {
			var output bytes.Buffer
			args := append(append([]string{}, prefix...), "--config", "missing-fixture.yaml", flag)
			err := Run(context.Background(), args, &output)
			if err == nil || !strings.Contains(err.Error(), "--smart-draft-evidence 仅适用于 plan --module smart-draft") || strings.Contains(err.Error(), "private-fixture") || output.Len() != 0 {
				t.Fatalf("unexpected argument handling for %v: %v, %q", prefix, err, output.String())
			}
		}
	}
}

func TestSmartDraftPlanRejectsInvalidEvidenceWithoutEchoingIt(t *testing.T) {
	const header = "database,schema,draft_id,user_id,tenant_id\n"
	const row = "fixture,public,10,1,20\n"
	var overLimit strings.Builder
	for i := 1; i <= 501; i++ {
		fmt.Fprintf(&overLimit, "fixture,public,%d,1,20\n", i)
	}
	for name, content := range map[string]string{
		"empty":                   "",
		"no entries":              header,
		"schedule header":         "database,schema,schedule_id,user_id,tenant_id\n" + row,
		"unexpected header":       "database,schema,draft_id,user_id,current_tenant\n" + row,
		"duplicate draft":         header + row + "fixture,public,10,2,20\n",
		"mixed database":          header + row + "other,public,11,1,20\n",
		"mixed schema":            header + row + "fixture,other,11,1,20\n",
		"empty database":          header + ",public,10,1,20\n",
		"blank schema":            header + "fixture, ,10,1,20\n",
		"zero draft":              header + "fixture,public,0,1,20\n",
		"zero user":               header + "fixture,public,10,0,20\n",
		"zero tenant":             header + "fixture,public,10,1,0\n",
		"negative id":             header + "fixture,public,-1,1,20\n",
		"bigint overflow":         header + "fixture,public,10,1,9223372036854775808\n",
		"bad id":                  header + "fixture,public,10,private-fixture-value,20\n",
		"unexpected trailing row": header + row + "private-fixture-value\n",
		"too many rows":           header + overLimit.String(),
		"too many bytes":          header + row + strings.Repeat("\n", 64*1024),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "private-fixture.csv")
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			err := Run(context.Background(), []string{"plan", "--module", "smart-draft", "--config", "missing-fixture.yaml", "--smart-draft-evidence", path}, &output)
			if !errors.Is(err, ErrInvalidSmartDraftEvidence) || strings.Contains(err.Error(), "private-fixture") || output.Len() != 0 {
				t.Fatalf("expected redacted evidence error before config: %v, %q", err, output.String())
			}
		})
	}
	for _, path := range []string{"", t.TempDir(), filepath.Join(t.TempDir(), "missing-private-fixture.csv")} {
		var output bytes.Buffer
		err := Run(context.Background(), []string{"--module", "smart-draft", "--config", "missing-fixture.yaml", "--smart-draft-evidence", path}, &output)
		if !errors.Is(err, ErrInvalidSmartDraftEvidence) || output.Len() != 0 {
			t.Fatalf("non-file evidence: %v, %q", err, output.String())
		}
	}
}

func TestSmartDraftPlanAcceptsBoundedEvidenceWithoutLeakingIt(t *testing.T) {
	var content strings.Builder
	content.WriteString("database,schema,draft_id,user_id,tenant_id\n")
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&content, "fixture,public,%d,1,9223372036854775807\n", i)
	}
	path := filepath.Join(t.TempDir(), "private-fixture.csv")
	if err := os.WriteFile(path, []byte(content.String()), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err := Run(context.Background(), []string{"plan", "--module", "smart-draft", "--config", "missing-fixture.yaml", "--smart-draft-evidence", path}, &output)
	if err == nil || err.Error() != "读取指定的配置文件失败" || output.Len() != 0 {
		t.Fatalf("valid evidence should reach config without output: %v, %q", err, output.String())
	}
}
