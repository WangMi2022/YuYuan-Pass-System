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
	maxSmartDraftEvidenceBytes = 64 * 1024
	maxSmartDraftEvidenceRows  = 500
)

var (
	ErrInvalidSmartDraftEvidence = errors.New("草稿证据文件无效：需要不超过 64 KiB、1–500 条不重复草稿的 CSV")
	ErrSmartDraftEvidenceTarget  = errors.New("草稿证据与目标数据库或 schema 不一致")
)

// Only independently verified historical draft ownership belongs here. Neither
// the current organization nor source_id/payload is a source of this evidence.
type smartDraftEvidence struct {
	database string
	schema   string
	rowsJSON string
}

type smartDraftEvidenceRow struct {
	DraftID  int64 `json:"draft_id"`
	UserID   int64 `json:"user_id"`
	TenantID int64 `json:"tenant_id"`
}

func loadSmartDraftEvidence(path string) (smartDraftEvidence, error) {
	var evidence smartDraftEvidence
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSmartDraftEvidenceBytes {
		return evidence, ErrInvalidSmartDraftEvidence
	}
	file, err := os.Open(path)
	if err != nil {
		return evidence, ErrInvalidSmartDraftEvidence
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return evidence, ErrInvalidSmartDraftEvidence
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSmartDraftEvidenceBytes+1))
	if err != nil || len(data) > maxSmartDraftEvidenceBytes {
		return evidence, ErrInvalidSmartDraftEvidence
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = 5
	records, err := reader.ReadAll()
	if err != nil || len(records) <= 1 || len(records)-1 > maxSmartDraftEvidenceRows ||
		!slices.Equal(records[0], []string{"database", "schema", "draft_id", "user_id", "tenant_id"}) {
		return evidence, ErrInvalidSmartDraftEvidence
	}
	database, schema := records[1][0], records[1][1]
	if strings.TrimSpace(database) == "" || strings.TrimSpace(schema) == "" {
		return evidence, ErrInvalidSmartDraftEvidence
	}
	rows := make([]smartDraftEvidenceRow, 0, len(records)-1)
	seen := make(map[int64]bool, len(records)-1)
	for _, record := range records[1:] {
		if record[0] != database || record[1] != schema {
			return evidence, ErrInvalidSmartDraftEvidence
		}
		var ids [3]int64
		for i := range ids {
			id, err := strconv.ParseInt(record[i+2], 10, 64)
			if err != nil || id <= 0 {
				return evidence, ErrInvalidSmartDraftEvidence
			}
			ids[i] = id
		}
		if seen[ids[0]] {
			return evidence, ErrInvalidSmartDraftEvidence
		}
		seen[ids[0]] = true
		rows = append(rows, smartDraftEvidenceRow{ids[0], ids[1], ids[2]})
	}
	payload, err := json.Marshal(rows)
	if err != nil {
		return evidence, ErrInvalidSmartDraftEvidence
	}
	return smartDraftEvidence{database: database, schema: schema, rowsJSON: string(payload)}, nil
}

func (e smartDraftEvidence) validateTarget(database, schema string) error {
	if e.rowsJSON != "" && (e.database != database || e.schema != schema) {
		return ErrSmartDraftEvidenceTarget
	}
	return nil
}

func (e smartDraftEvidence) argument() string {
	if e.rowsJSON == "" {
		return "[]"
	}
	return e.rowsJSON
}
