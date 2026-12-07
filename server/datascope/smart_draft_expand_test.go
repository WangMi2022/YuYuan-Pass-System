package datascope

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSmartDraftExpansionRequiresExplicitTargetAndOwnConfirmation(t *testing.T) {
	for _, flags := range [][]string{
		nil,
		{"--expect-db", "maa_datascope_test", "--confirm-smart-draft-expand"},
		{"--expect-schema", "fixture", "--confirm-smart-draft-expand"},
		{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture"},
		{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-smart-draft-expand=false"},
		{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-smart-draft-expand", "--confirm-bootstrap=false"},
		{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-smart-draft-expand", "--confirm-schedule-expand=false"},
	} {
		var output bytes.Buffer
		err := Run(context.Background(), append([]string{"expand-smart-draft", "--config", "missing-fixture.yaml"}, flags...), &output)
		if err == nil || err.Error() != "草稿扩展必须同时指定 --expect-db、--expect-schema 和 --confirm-smart-draft-expand" || output.Len() != 0 {
			t.Fatalf("expected target and separate confirmation before config: %v, %q", err, output.String())
		}
	}
	var output bytes.Buffer
	err := Run(context.Background(), []string{"expand-smart-draft", "--config", "missing-fixture.yaml", "--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-smart-draft-expand"}, &output)
	if err == nil || err.Error() != "读取指定的配置文件失败" || output.Len() != 0 {
		t.Fatalf("confirmed command must reach config loading: %v, %q", err, output.String())
	}
}

func TestSmartDraftExpansionConfirmationCannotLeakIntoOtherModes(t *testing.T) {
	for _, mode := range []string{"plan", "bootstrap", "expand-schedule", "backfill-schedule"} {
		for _, flag := range []string{"--confirm-smart-draft-expand", "--confirm-smart-draft-expand=false"} {
			var output bytes.Buffer
			err := Run(context.Background(), []string{mode, "--config", "missing-fixture.yaml", flag}, &output)
			if err == nil || !strings.Contains(err.Error(), "--confirm-smart-draft-expand 仅适用于 expand-smart-draft") || output.Len() != 0 {
				t.Fatalf("expected expansion-only confirmation validation: %v, %q", err, output.String())
			}
		}
	}
}
