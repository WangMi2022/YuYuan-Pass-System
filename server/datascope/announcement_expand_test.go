package datascope

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAnnouncementExpansionCommandGuards(t *testing.T) {
	valid := []string{"expand-announcement", "--config", "missing-fixture.yaml", "--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-announcement-expand"}
	for _, extra := range [][]string{
		{"--confirm-bootstrap=false"}, {"--confirm-schedule-expand=false"}, {"--confirm-smart-draft-expand=false"},
		{"--confirm-schedule-backfill=false"}, {"--confirm-smart-draft-backfill=false"},
		{"--module="}, {"--module", "announcement"}, {"--schedule-evidence="}, {"--smart-draft-evidence="},
		{"--observe-schedule-scope=false"}, {"--batch-size", "0"},
	} {
		t.Run(strings.Join(extra, " "), func(t *testing.T) {
			var out bytes.Buffer
			err := Run(context.Background(), append(append([]string{}, valid...), extra...), &out)
			if err == nil || strings.Contains(err.Error(), "读取指定的配置文件失败") || out.Len() != 0 {
				t.Fatalf("mixed flags must fail before config: %q, %v", out.String(), err)
			}
		})
	}
	for _, args := range [][]string{
		nil,
		{"--expect-db", "maa_datascope_test", "--confirm-announcement-expand"},
		{"--expect-schema", "fixture", "--confirm-announcement-expand"},
		{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture"},
		{"--expect-db=", "--expect-schema", "fixture", "--confirm-announcement-expand"},
		{"--expect-db", "maa_datascope_test", "--expect-schema=", "--confirm-announcement-expand"},
		{"--expect-db", "maa_datascope_test", "--expect-schema", "fixture", "--confirm-announcement-expand=false"},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), append([]string{"expand-announcement", "--config", "missing-fixture.yaml"}, args...), &out)
		if err == nil || err.Error() != "公告扩展必须同时指定 --expect-db、--expect-schema 和 --confirm-announcement-expand" || out.Len() != 0 {
			t.Fatalf("explicit independent target and confirmation required before config: %q, %v", out.String(), err)
		}
	}
	var out bytes.Buffer
	if err := Run(context.Background(), valid, &out); err == nil || err.Error() != "读取指定的配置文件失败" || out.Len() != 0 {
		t.Fatalf("valid expansion must reach configuration: %q, %v", out.String(), err)
	}
	for _, mode := range []string{"plan", "bootstrap", "expand-schedule", "expand-smart-draft", "backfill-schedule", "backfill-smart-draft"} {
		for _, confirmation := range []string{"--confirm-announcement-expand", "--confirm-announcement-expand=false"} {
			out.Reset()
			err := Run(context.Background(), []string{mode, "--config", "missing-fixture.yaml", confirmation}, &out)
			if err == nil || !strings.Contains(err.Error(), "--confirm-announcement-expand 仅适用于 expand-announcement") || out.Len() != 0 {
				t.Fatalf("announcement confirmation leaked into %s: %q, %v", mode, out.String(), err)
			}
		}
	}
}
