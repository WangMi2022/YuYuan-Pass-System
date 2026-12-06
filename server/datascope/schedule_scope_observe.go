package datascope

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed schedule_scope_observe.sql
var scheduleScopeObservationSQL string

type ScheduleScopeObservation struct {
	State         string                           `json:"state"`
	Blockers      []string                         `json:"blockers"`
	Schedules     *ScheduleScopeCounts             `json:"schedules,omitempty"`
	Notifications *ScheduleNotificationScopeCounts `json:"notifications,omitempty"`
}

type ScheduleScopeCounts struct {
	LegacyEligible int64            `json:"legacyEligible"`
	ScopedEligible int64            `json:"scopedEligible"`
	Excluded       map[string]int64 `json:"excluded"`
}

type ScheduleNotificationScopeCounts struct {
	ScheduleScopeCounts
	LegacyUnread int64 `json:"legacyUnread"`
	ScopedUnread int64 `json:"scopedUnread"`
}

func (c *ScheduleScopeCounts) add(reason string, count int64) {
	c.LegacyEligible += count
	if reason == "" {
		c.ScopedEligible += count
	} else {
		c.Excluded[reason] += count
	}
}

// observeScheduleScope compares two unpaginated row populations from the
// plan's read-only snapshot. It never grants access or projects row contents.
func observeScheduleScope(ctx context.Context, tx *sql.Tx, schedule *ScheduleReport, organizationReady bool) (*ScheduleScopeObservation, error) {
	if schedule.Schema != "available" {
		return &ScheduleScopeObservation{State: "blocked", Blockers: []string{"schedule_schema_unavailable"}}, nil
	}
	out := &ScheduleScopeObservation{State: "blocked", Blockers: scheduleTenantBlockers(organizationReady, schedule.TenantSchema)}
	if len(out.Blockers) != 0 {
		return out, nil
	}
	var readStateAvailable bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_catalog.pg_attribute a
		WHERE a.attrelid = 'work_schedule_notifications'::regclass
		  AND a.attname = 'read_at' AND a.attnum > 0 AND NOT a.attisdropped
		  AND a.atttypid IN ('pg_catalog.timestamp'::regtype, 'pg_catalog.timestamptz'::regtype)
	)`).Scan(&readStateAvailable); err != nil {
		return nil, err
	}
	if !readStateAvailable {
		out.Blockers = append(out.Blockers, "schedule_notification_read_state_unavailable")
		return out, nil
	}

	rows, err := tx.QueryContext(ctx, fmt.Sprintf(scheduleScopeObservationSQL, verifiedOrganization))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out.State = "available"
	out.Schedules = &ScheduleScopeCounts{Excluded: make(map[string]int64)}
	out.Notifications = &ScheduleNotificationScopeCounts{
		ScheduleScopeCounts: ScheduleScopeCounts{Excluded: make(map[string]int64)},
	}
	for rows.Next() {
		var notification bool
		var reason string
		var count, unread int64
		if err := rows.Scan(&notification, &reason, &count, &unread); err != nil {
			return nil, err
		}
		if !notification {
			out.Schedules.add(reason, count)
			continue
		}
		out.Notifications.add(reason, count)
		out.Notifications.LegacyUnread += unread
		if reason == "" {
			out.Notifications.ScopedUnread += unread
		}
	}
	return out, rows.Err()
}
