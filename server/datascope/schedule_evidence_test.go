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

func TestScheduleBackfillRequiresHistoricalEvidenceBeforeOpeningConfig(t *testing.T) {
	for _, flags := range [][]string{nil, {"--schedule-evidence="}} {
		var out bytes.Buffer
		args := []string{"backfill-schedule", "--config", "missing-fixture.yaml", "--expect-db", "fixture",
			"--expect-schema", "public", "--batch-size", "1", "--confirm-schedule-backfill"}
		if err := Run(context.Background(), append(args, flags...), &out); !errors.Is(err, ErrScheduleEvidenceRequired) || out.Len() != 0 {
			t.Fatalf("expected evidence requirement before opening config; got %v", err)
		}
	}
}

func TestScheduleEvidenceIsOnlyAcceptedByScheduleCommands(t *testing.T) {
	for _, mode := range []string{"plan", "bootstrap", "expand-schedule"} {
		var out bytes.Buffer
		args := []string{mode, "--config", "missing-fixture.yaml", "--schedule-evidence", "secret-fixture-name.csv"}
		err := Run(context.Background(), args, &out)
		if err == nil || !strings.Contains(err.Error(), "--schedule-evidence 仅适用于") ||
			strings.Contains(err.Error(), "secret-fixture-name") || out.Len() != 0 {
			t.Fatalf("unexpected response for %s: %v", mode, err)
		}
	}
}

func TestSchedulePlanRejectsInvalidEvidenceWithoutEchoingIt(t *testing.T) {
	const header = "database,schema,schedule_id,user_id,tenant_id\n"
	const row = "fixture,public,10,1,20\n"
	var overRowLimit strings.Builder
	for i := 1; i <= 501; i++ {
		fmt.Fprintf(&overRowLimit, "fixture,public,%d,1,20\n", i)
	}
	for name, content := range map[string]string{
		"empty":                   "",
		"no entries":              header,
		"unexpected header":       "database,schema,schedule_id,user_id,current_tenant\n" + row,
		"duplicate schedule":      header + row + "fixture,public,10,2,20\n",
		"mixed target":            header + row + "fixture,other,11,1,20\n",
		"zero id":                 header + "fixture,public,10,0,20\n",
		"negative id":             header + "fixture,public,-1,1,20\n",
		"bigint overflow":         header + "fixture,public,10,1,9223372036854775808\n",
		"bad id":                  header + "fixture,public,10,secret-fixture-value,20\n",
		"unexpected trailing row": header + row + "secret-fixture-value\n",
		"too many rows":           header + overRowLimit.String(),
		"too many bytes":          header + row + strings.Repeat("\n", 64*1024),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secret-fixture-name.csv")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := Run(context.Background(), []string{"plan", "--module", "schedule", "--config", "missing-fixture.yaml", "--schedule-evidence", path}, &out)
			if !errors.Is(err, ErrInvalidScheduleEvidence) || strings.Contains(err.Error(), "secret-fixture-") || out.Len() != 0 {
				t.Fatalf("expected a redacted evidence error before reading config; got %v", err)
			}
		})
	}
}
