package datascope

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
)

const (
	maxScheduleEvidenceBytes = 64 * 1024
	maxScheduleEvidenceRows  = 500
)

var (
	ErrScheduleEvidenceRequired = errors.New("日程回填必须提供 --schedule-evidence 历史归属证据")
	ErrInvalidScheduleEvidence  = errors.New("日程证据文件无效：需要不超过 64 KiB、1–500 条不重复日程的 CSV")
	ErrScheduleEvidenceTarget   = errors.New("日程证据与目标数据库或 schema 不一致")
)

// Evidence is explicitly supplied by an operator who verified historical
// ownership. Current membership can corroborate it, not substitute for it.
type scheduleEvidence struct {
	database string
	schema   string
	rowsJSON string
}

type scheduleEvidenceRow struct {
	ScheduleID int64 `json:"schedule_id"`
	UserID     int64 `json:"user_id"`
	TenantID   int64 `json:"tenant_id"`
}

func loadScheduleEvidence(path string) (scheduleEvidence, error) {
	var evidence scheduleEvidence
	// Refuse unbounded streams (including FIFOs) and never echo file paths,
	// field values or encoding/csv parsing errors back to the CLI.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxScheduleEvidenceBytes {
		return evidence, ErrInvalidScheduleEvidence
	}
	file, err := os.Open(path)
	if err != nil {
		return evidence, ErrInvalidScheduleEvidence
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return evidence, ErrInvalidScheduleEvidence
	}
	data, err := io.ReadAll(io.LimitReader(file, maxScheduleEvidenceBytes+1))
	if err != nil || len(data) > maxScheduleEvidenceBytes {
		return evidence, ErrInvalidScheduleEvidence
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = 5
	records, err := reader.ReadAll()
	if err != nil || len(records) <= 1 || len(records)-1 > maxScheduleEvidenceRows ||
		!slices.Equal(records[0], []string{"database", "schema", "schedule_id", "user_id", "tenant_id"}) {
		return evidence, ErrInvalidScheduleEvidence
	}
	database, schema := records[1][0], records[1][1]
	if strings.TrimSpace(database) == "" || strings.TrimSpace(schema) == "" {
		return evidence, ErrInvalidScheduleEvidence
	}
	rows := make([]scheduleEvidenceRow, 0, len(records)-1)
	seen := make(map[int64]bool, len(records)-1)
	for _, record := range records[1:] {
		if record[0] != database || record[1] != schema {
			return evidence, ErrInvalidScheduleEvidence
		}
		var ids [3]int64
		for i := range ids {
			id, err := strconv.ParseInt(record[i+2], 10, 64)
			if err != nil || id <= 0 {
				return evidence, ErrInvalidScheduleEvidence
			}
			ids[i] = id
		}
		if seen[ids[0]] {
			return evidence, ErrInvalidScheduleEvidence
		}
		seen[ids[0]] = true
		rows = append(rows, scheduleEvidenceRow{ids[0], ids[1], ids[2]})
	}
	payload, err := json.Marshal(rows)
	if err != nil {
		return evidence, ErrInvalidScheduleEvidence
	}
	return scheduleEvidence{database: database, schema: schema, rowsJSON: string(payload)}, nil
}

func (e scheduleEvidence) validateTarget(database, schema string) error {
	if e.rowsJSON != "" && (e.database != database || e.schema != schema) {
		return ErrScheduleEvidenceTarget
	}
	return nil
}

func (e scheduleEvidence) argument() string {
	if e.rowsJSON == "" {
		return "[]"
	}
	return e.rowsJSON
}
