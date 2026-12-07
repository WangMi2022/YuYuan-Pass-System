package datascope

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAnnouncementPlanArguments(t *testing.T) {
	for _, prefix := range [][]string{nil, {"plan"}} {
		var output bytes.Buffer
		args := append(append([]string{}, prefix...), "--module", "announcement", "--config", "missing-fixture.yaml")
		err := Run(context.Background(), args, &output)
		if err == nil || err.Error() != "读取指定的配置文件失败" || output.Len() != 0 {
			t.Fatalf("announcement plan must reach config loading: %v, %q", err, output.String())
		}
	}
	for _, mode := range []string{"bootstrap", "expand-schedule", "expand-smart-draft", "backfill-schedule", "backfill-smart-draft"} {
		t.Run(mode, func(t *testing.T) {
			var output bytes.Buffer
			err := Run(context.Background(), []string{mode, "--module", "announcement", "--config", "missing-fixture.yaml"}, &output)
			if err == nil || !strings.Contains(err.Error(), "--module announcement") || output.Len() != 0 {
				t.Fatalf("want module validation before config: %v, %q", err, output.String())
			}
		})
	}
	for _, option := range []string{
		"--schedule-evidence=", "--schedule-evidence=private-fixture",
		"--smart-draft-evidence=", "--smart-draft-evidence=private-fixture",
		"--observe-schedule-scope", "--observe-schedule-scope=false",
		"--expect-db=", "--expect-db=private-fixture", "--expect-schema=", "--expect-schema=private-fixture",
		"--batch-size=0", "--batch-size=1",
		"--confirm-bootstrap", "--confirm-bootstrap=false",
		"--confirm-schedule-expand", "--confirm-schedule-expand=false",
		"--confirm-smart-draft-expand", "--confirm-smart-draft-expand=false",
		"--confirm-schedule-backfill", "--confirm-schedule-backfill=false",
		"--confirm-smart-draft-backfill", "--confirm-smart-draft-backfill=false",
	} {
		t.Run(option, func(t *testing.T) {
			var output bytes.Buffer
			err := Run(context.Background(), []string{"plan", "--module", "announcement", "--config", "missing-fixture.yaml", option}, &output)
			if err == nil || strings.Contains(err.Error(), "读取指定的配置文件失败") || strings.Contains(err.Error(), "private-fixture") || output.Len() != 0 {
				t.Fatalf("want incompatible option rejected before config without input disclosure: %v, %q", err, output.String())
			}
		})
	}
	var output bytes.Buffer
	if err := Run(context.Background(), []string{"--help"}, &output); err != nil || !strings.Contains(output.String(), "--module announcement") {
		t.Fatalf("help must document announcement entry: %v, %q", err, output.String())
	}
}
