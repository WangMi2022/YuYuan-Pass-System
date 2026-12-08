package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	announcementService "github.com/WangMi2022/mit-assets-admin/server/plugin/announcement/service"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model"
	scheduleRequest "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/request"
	scheduleResponse "github.com/WangMi2022/mit-assets-admin/server/plugin/schedule/model/response"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxImportedSchedules = 200
)

var WorkSchedule = new(workScheduleService)

type workScheduleService struct{}

var reminderWorkerOnce sync.Once

func ownedScheduleQuery(db *gorm.DB, userID uint) *gorm.DB {
	// Project the model rather than SELECT * so additive tenant columns don't
	// change the shape of cached queries or require extra column read grants.
	return db.Session(&gorm.Session{QueryFields: true}).
		Model(&model.WorkSchedule{}).Where("user_id = ?", userID)
}

func (s *workScheduleService) List(ctx context.Context, userID uint) ([]scheduleResponse.WorkSchedule, error) {
	if userID == 0 {
		return nil, errors.New("用户未登录")
	}

	schedules, err := loadCalendarSchedules(global.MAA_DB.WithContext(ctx), userID, "")
	if err != nil {
		return nil, err
	}

	result := make([]scheduleResponse.WorkSchedule, 0, len(schedules))
	for _, item := range schedules {
		result = append(result, toScheduleResponse(item))
	}
	return result, nil
}

// ListOccurrences expands a user's one-off and recurring schedules over an
// inclusive date range. Consumers receive the actual occurrence date/time,
// rather than the recurrence rule's original start date.
func (s *workScheduleService) ListOccurrences(ctx context.Context, userID uint, from, to time.Time) ([]scheduleResponse.WorkSchedule, error) {
	if userID == 0 {
		return nil, errors.New("用户未登录")
	}
	from = startOfDay(from)
	to = startOfDay(to)
	if to.Before(from) {
		return nil, errors.New("开始日期不能晚于结束日期")
	}

	schedules, err := loadCalendarSchedules(global.MAA_DB.WithContext(ctx), userID, to.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}

	occurrences := make([]scheduleResponse.WorkSchedule, 0, len(schedules))
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		for _, schedule := range schedules {
			occurrence, ok := occurrenceAt(schedule, day)
			if !ok {
				continue
			}
			item := toScheduleResponse(schedule)
			item.Date = occurrence.Format("2006-01-02")
			item.Time = occurrence.Format("15:04")
			occurrences = append(occurrences, item)
		}
	}
	return occurrences, nil
}

func (s *workScheduleService) Create(ctx context.Context, userID uint, payload scheduleRequest.WorkScheduleUpsert) (scheduleResponse.WorkSchedule, error) {
	return s.create(ctx, userID, payload, false)
}

// CreateOnce reuses an active schedule with the caller's stable client key only
// after payload and (when enabled) current tenant verification. It never changes
// the existing schedule. Concurrent first inserts can fail and be retried.
func (s *workScheduleService) CreateOnce(ctx context.Context, userID uint, payload scheduleRequest.WorkScheduleUpsert) (scheduleResponse.WorkSchedule, error) {
	return s.create(ctx, userID, payload, true)
}

func (s *workScheduleService) create(ctx context.Context, userID uint, payload scheduleRequest.WorkScheduleUpsert, reuseExisting bool) (scheduleResponse.WorkSchedule, error) {
	if userID == 0 {
		return scheduleResponse.WorkSchedule{}, errors.New("用户未登录")
	}
	schedule, err := scheduleFromPayload(userID, payload)
	if err != nil {
		return scheduleResponse.WorkSchedule{}, err
	}
	if schedule.ClientKey == "" {
		if reuseExisting {
			return scheduleResponse.WorkSchedule{}, errors.New("请提供日程客户端标识")
		}
		schedule.ClientKey = "server-" + uuid.NewString()
	}
	if err = createScheduleRecord(global.MAA_DB.WithContext(ctx), &schedule, reuseExisting); err != nil {
		return scheduleResponse.WorkSchedule{}, err
	}
	return toScheduleResponse(schedule), nil
}

func (s *workScheduleService) Update(ctx context.Context, userID uint, payload scheduleRequest.WorkScheduleUpsert) (scheduleResponse.WorkSchedule, error) {
	if userID == 0 || payload.ID == 0 {
		return scheduleResponse.WorkSchedule{}, errors.New("日程参数不正确")
	}

	updated, err := scheduleFromPayload(userID, payload)
	if err != nil {
		return scheduleResponse.WorkSchedule{}, err
	}

	db := global.MAA_DB.WithContext(ctx)
	if scheduleTenantCalendarEditEnabled() {
		schedule, err := editTenantSchedule(db, userID, payload.ID, &updated)
		if err != nil {
			return scheduleResponse.WorkSchedule{}, err
		}
		return toScheduleResponse(schedule), nil
	}
	var schedule model.WorkSchedule
	if err = withLegacyScheduleSchema(db, true, func(tx *gorm.DB, schema legacyScheduleSchema) error {
		schedules := schema.table(tx, legacyScheduleTable)
		if err := ownedScheduleQuery(schedules, userID).Where("id = ?", payload.ID).First(&schedule).Error; err != nil {
			return err
		}
		updated.ID = schedule.ID
		updated.ClientKey = schedule.ClientKey
		result := schedules.Model(&model.WorkSchedule{}).
			Where("id = ? AND user_id = ?", schedule.ID, userID).
			Updates(scheduleUpdates(updated))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := clearScheduleNotifications(schema.table(tx, legacyReminderTable), userID, schedule.ID); err != nil {
			return err
		}
		if schema == "" {
			return nil
		}
		return ownedScheduleQuery(schedules, userID).Where("id = ?", schedule.ID).First(&schedule).Error
	}); err != nil {
		return scheduleResponse.WorkSchedule{}, err
	}
	if db.Dialector.Name() != "postgres" {
		if err := ownedScheduleQuery(db, userID).Where("id = ?", schedule.ID).First(&schedule).Error; err != nil {
			return scheduleResponse.WorkSchedule{}, err
		}
	}
	return toScheduleResponse(schedule), nil
}

func (s *workScheduleService) Delete(ctx context.Context, userID, id uint) error {
	if userID == 0 || id == 0 {
		return errors.New("日程参数不正确")
	}
	db := global.MAA_DB.WithContext(ctx)
	if scheduleTenantCalendarEditEnabled() {
		_, err := editTenantSchedule(db, userID, id, nil)
		return err
	}
	return withLegacyScheduleSchema(db, true, func(tx *gorm.DB, schema legacyScheduleSchema) error {
		result := schema.table(tx, legacyScheduleTable).Where("id = ? AND user_id = ?", id, userID).Delete(&model.WorkSchedule{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return clearScheduleNotifications(schema.table(tx, legacyReminderTable), userID, id)
	})
}

func clearScheduleNotifications(db *gorm.DB, userID, scheduleID uint) error {
	// Notifications use a unique occurrence key. They must be physically removed
	// so a revised schedule can create a fresh reminder for the same occurrence.
	return db.Unscoped().Where("user_id = ? AND schedule_id = ?", userID, scheduleID).
		Delete(&model.WorkScheduleNotification{}).Error
}

// ImportLegacy creates entries from the browser-only calendar exactly once per
// client key. Existing server entries are deliberately never overwritten. The
// authenticated importer does not prove the original tenant of browser data;
// keep these rows unassigned even when new schedules use tenant dual writes.
func (s *workScheduleService) ImportLegacy(ctx context.Context, userID uint, payload scheduleRequest.LegacyScheduleImport) (int, error) {
	if userID == 0 {
		return 0, errors.New("用户未登录")
	}
	if len(payload.Schedules) == 0 {
		return 0, nil
	}
	if len(payload.Schedules) > maxImportedSchedules {
		return 0, fmt.Errorf("一次最多导入 %d 条日程", maxImportedSchedules)
	}

	prepared := make([]model.WorkSchedule, 0, len(payload.Schedules))
	seenKeys := make(map[string]struct{}, len(payload.Schedules))
	for index, item := range payload.Schedules {
		item.ClientKey = strings.TrimSpace(item.ClientKey)
		if item.ClientKey == "" {
			return 0, fmt.Errorf("第 %d 条日程缺少迁移标识", index+1)
		}
		if _, exists := seenKeys[item.ClientKey]; exists {
			continue
		}
		seenKeys[item.ClientKey] = struct{}{}
		schedule, err := scheduleFromPayload(userID, item)
		if err != nil {
			return 0, fmt.Errorf("第 %d 条日程无效：%w", index+1, err)
		}
		prepared = append(prepared, schedule)
	}

	// Deduplicate before sorting so the first browser entry still wins. All
	// overlapping batches then compete for unique client keys in the same order.
	slices.SortFunc(prepared, func(a, b model.WorkSchedule) int {
		return strings.Compare(a.ClientKey, b.ClientKey)
	})
	created := 0
	err := withLegacyScheduleSchema(global.MAA_DB.WithContext(ctx), true, func(tx *gorm.DB, schema legacyScheduleSchema) error {
		for _, schedule := range prepared {
			result := schema.table(tx, legacyScheduleTable).Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "user_id"}, {Name: "client_key"}},
				DoNothing: true,
			}).Create(&schedule)
			if result.Error != nil {
				return result.Error
			}
			created += int(result.RowsAffected)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return created, nil
}

// ownedScheduleNotifications is the inbox scope for both reads and updates.
// Old or inconsistent rows are not actionable unless their exact parent still
// belongs to the recipient. EXISTS also works in an ordinary UPDATE WHERE.
func ownedScheduleNotifications(db *gorm.DB, schema legacyScheduleSchema, userID uint) *gorm.DB {
	return schema.table(db, legacyReminderTable).Model(&model.WorkScheduleNotification{}).
		Where("work_schedule_notifications.user_id = ?", userID).
		Where(`EXISTS (SELECT 1 FROM ` + schema.relation(legacyScheduleTable) + ` schedule_parent
			WHERE schedule_parent.id = work_schedule_notifications.schedule_id
			  AND schedule_parent.user_id = work_schedule_notifications.user_id
			  AND schedule_parent.deleted_at IS NULL)`)
}

func (s *workScheduleService) Notifications(ctx context.Context, userID uint, limit int) (scheduleResponse.NotificationResult, error) {
	result := scheduleResponse.NotificationResult{List: make([]scheduleResponse.NotificationItem, 0)}
	if userID == 0 {
		return result, errors.New("用户未登录")
	}
	if limit <= 0 || limit > 50 {
		limit = 12
	}

	db := global.MAA_DB.WithContext(ctx)
	if scheduleTenantInboxEnabled() {
		return tenantScheduleNotifications(db, userID, limit)
	}
	err := withLegacyScheduleSchema(db, false, func(tx *gorm.DB, schema legacyScheduleSchema) error {
		var err error
		result, err = readScheduleNotifications(ownedScheduleNotifications(tx, schema, userID), limit)
		return err
	})
	if err != nil && db.Dialector.Name() == "postgres" {
		return scheduleResponse.NotificationResult{List: make([]scheduleResponse.NotificationItem, 0)}, err
	}
	return result, err
}

func readScheduleNotifications(query *gorm.DB, limit int) (scheduleResponse.NotificationResult, error) {
	result := scheduleResponse.NotificationResult{List: make([]scheduleResponse.NotificationItem, 0)}
	// Keep the current unread-only inbox. Count and listing fork the same
	// predicate so ordering and the page limit never affect the unread total.
	unread := query.Where("work_schedule_notifications.read_at IS NULL").Session(&gorm.Session{})
	if err := unread.Count(&result.UnreadCount).Error; err != nil {
		return result, err
	}

	var notifications []model.WorkScheduleNotification
	// A stable projection keeps cached plans and legacy column grants valid after expansion.
	if err := unread.Select("id", "schedule_id", "occurrence_at", "title", "content", "read_at").
		Order("work_schedule_notifications.occurrence_at DESC, work_schedule_notifications.id DESC").
		Limit(limit).Find(&notifications).Error; err != nil {
		return result, err
	}
	result.List = make([]scheduleResponse.NotificationItem, 0, len(notifications))
	for _, item := range notifications {
		result.List = append(result.List, scheduleResponse.NotificationItem{
			ID:           item.ID,
			ScheduleID:   item.ScheduleID,
			OccurrenceAt: item.OccurrenceAt,
			Title:        item.Title,
			Content:      item.Content,
			IsRead:       item.ReadAt != nil,
		})
	}
	return result, nil
}

func (s *workScheduleService) MarkNotificationRead(ctx context.Context, userID, id uint) error {
	if userID == 0 || id == 0 {
		return errors.New("提醒参数不正确")
	}
	db := global.MAA_DB.WithContext(ctx)
	if scheduleTenantInboxEnabled() {
		return markTenantInbox(db, userID, id)
	}
	return withLegacyScheduleSchema(db, false, func(tx *gorm.DB, schema legacyScheduleSchema) error {
		return markScheduleNotificationRead(ownedScheduleNotifications(tx, schema, userID).
			Where("work_schedule_notifications.id = ?", id))
	})
}

func markScheduleNotificationRead(query *gorm.DB) error {
	now := time.Now()
	target := query.Session(&gorm.Session{})
	result := target.Where("work_schedule_notifications.read_at IS NULL").Update("read_at", now)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		// Repeated marks succeed only for an already-read reminder in scope.
		var count int64
		if err := target.Where("work_schedule_notifications.read_at IS NOT NULL").Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return gorm.ErrRecordNotFound
		}
	}
	return nil
}

func (s *workScheduleService) MarkAllNotificationsRead(ctx context.Context, userID uint) error {
	if userID == 0 {
		return errors.New("用户未登录")
	}
	db := global.MAA_DB.WithContext(ctx)
	if scheduleTenantInboxEnabled() {
		return markTenantInbox(db, userID, 0)
	}
	return withLegacyScheduleSchema(db, false, func(tx *gorm.DB, schema legacyScheduleSchema) error {
		return ownedScheduleNotifications(tx, schema, userID).
			Where("work_schedule_notifications.read_at IS NULL").
			Update("read_at", time.Now()).Error
	})
}

// ScanDueNotifications records due occurrences from the start of the current
// day. The database unique index prevents duplicates across repeated scans.
func (s *workScheduleService) ScanDueNotifications(ctx context.Context, now time.Time) ([]model.WorkScheduleNotification, error) {
	db := global.MAA_DB.WithContext(ctx)
	var created []model.WorkScheduleNotification
	var err error
	if scheduleTenantDualWriteEnabled() {
		err = withinScheduleTenantWrite(db, func(tx *gorm.DB) error {
			created, err = scanDueNotifications(tx, now, true, "")
			return err
		})
	} else if db.Dialector.Name() != "postgres" {
		return scanDueNotifications(db, now, false, "")
	} else {
		err = withLegacyScheduleSchema(db, false, func(tx *gorm.DB, schema legacyScheduleSchema) error {
			created, err = scanDueNotifications(tx, now, false, schema)
			return err
		})
	}
	if err != nil {
		// The caller must not send notifications from a rolled-back scan.
		return nil, err
	}
	return created, nil
}

func scanDueNotifications(db *gorm.DB, now time.Time, tenantWrite bool, schema legacyScheduleSchema) ([]model.WorkScheduleNotification, error) {
	now = now.In(time.Local)
	windowStart := startOfDay(now)
	endDate := now.Format("2006-01-02")

	var schedules []model.WorkSchedule
	// Keep the global scan's cached result shape stable across tenant expansion.
	query := schema.table(db, legacyScheduleTable).Session(&gorm.Session{QueryFields: true}).Where("schedule_date <= ?", endDate)
	if tenantWrite || schema != "" {
		// Concurrent atomic scans must compete for occurrence keys in the
		// same order so neither holds a later key while waiting for an earlier one.
		query = query.Order("id ASC")
	}
	if err := query.Find(&schedules).Error; err != nil {
		return nil, err
	}

	created := make([]model.WorkScheduleNotification, 0)
	for day := startOfDay(windowStart); !day.After(startOfDay(now)); day = day.AddDate(0, 0, 1) {
		for _, schedule := range schedules {
			occurrenceAt, ok := occurrenceAt(schedule, day)
			if !ok || occurrenceAt.Before(windowStart) || occurrenceAt.After(now) {
				continue
			}
			notification := model.WorkScheduleNotification{
				UserID:       schedule.UserID,
				ScheduleID:   schedule.ID,
				OccurrenceAt: occurrenceAt,
				Title:        schedule.Title,
				Content:      reminderContent(schedule),
			}
			inserted, err := createDueScheduleReminder(schema.table(db, legacyReminderTable), &notification, tenantWrite, now)
			if err != nil {
				return created, err
			}
			if inserted {
				created = append(created, notification)
			}
		}
	}
	return created, nil
}

func (s *workScheduleService) StartReminderWorker() {
	reminderWorkerOnce.Do(func() {
		run := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			notifications, err := s.ScanDueNotifications(ctx, time.Now())
			if err != nil {
				global.MAA_LOG.Error("扫描日程提醒失败", zap.Error(err))
				return
			}
			for _, item := range notifications {
				announcementService.NotificationHub.PublishToUser(item.UserID, announcementService.NotificationEvent{
					ID:    item.ID,
					Title: item.Title,
					Kind:  "schedule",
				})
			}
		}

		if _, err := global.MAA_Timer.AddTaskByFuncWithSecond(
			"WorkScheduleReminder",
			"0 * * * * *",
			run,
			"个人日程到点提醒",
		); err != nil {
			global.MAA_LOG.Error("注册日程提醒定时任务失败", zap.Error(err))
			return
		}
		go run()
	})
}

func scheduleFromPayload(userID uint, payload scheduleRequest.WorkScheduleUpsert) (model.WorkSchedule, error) {
	date, err := parseScheduleDate(payload.Date)
	if err != nil {
		return model.WorkSchedule{}, err
	}
	timeValue, err := parseScheduleTime(payload.Time)
	if err != nil {
		return model.WorkSchedule{}, err
	}

	title := strings.TrimSpace(payload.Title)
	if title == "" {
		return model.WorkSchedule{}, errors.New("请填写日程名称")
	}
	if utf8.RuneCountInString(title) > 120 {
		return model.WorkSchedule{}, errors.New("日程名称不能超过 120 个字符")
	}
	typeValue := strings.TrimSpace(payload.Type)
	if typeValue == "" {
		return model.WorkSchedule{}, errors.New("请选择日程类型")
	}
	if utf8.RuneCountInString(typeValue) > 64 {
		return model.WorkSchedule{}, errors.New("日程类型不能超过 64 个字符")
	}
	note := strings.TrimSpace(payload.Note)
	if utf8.RuneCountInString(note) > 500 {
		return model.WorkSchedule{}, errors.New("备注不能超过 500 个字符")
	}
	clientKey := strings.TrimSpace(payload.ClientKey)
	if utf8.RuneCountInString(clientKey) > 128 {
		return model.WorkSchedule{}, errors.New("客户端标识不能超过 128 个字符")
	}

	recurrence := payload.Recurrence
	switch recurrence.Mode {
	case model.RecurrenceDaily, model.RecurrenceWeekly, model.RecurrenceMonthly:
	default:
		recurrence.Mode = model.RecurrenceWeekly
	}
	weekdays := normalizeRecurrenceValues(recurrence.Weekdays, recurrence.Weekday, weekdayFromDate(date), 1, 7)
	monthDays := normalizeRecurrenceValues(recurrence.MonthDays, recurrence.MonthDay, date.Day(), 1, 31)

	return model.WorkSchedule{
		UserID:              userID,
		ClientKey:           clientKey,
		Title:               title,
		ScheduleDate:        date.Format("2006-01-02"),
		ScheduleTime:        timeValue.Format("15:04"),
		Type:                typeValue,
		Note:                note,
		RecurrenceEnabled:   recurrence.Enabled,
		RecurrenceMode:      recurrence.Mode,
		RecurrenceWeekday:   weekdays[0],
		RecurrenceMonthDay:  monthDays[0],
		RecurrenceWeekdays:  encodeRecurrenceValues(weekdays),
		RecurrenceMonthDays: encodeRecurrenceValues(monthDays),
	}, nil
}

func scheduleUpdates(schedule model.WorkSchedule) map[string]any {
	return map[string]any{
		"title":                 schedule.Title,
		"schedule_date":         schedule.ScheduleDate,
		"schedule_time":         schedule.ScheduleTime,
		"type":                  schedule.Type,
		"note":                  schedule.Note,
		"recurrence_enabled":    schedule.RecurrenceEnabled,
		"recurrence_mode":       schedule.RecurrenceMode,
		"recurrence_weekday":    schedule.RecurrenceWeekday,
		"recurrence_month_day":  schedule.RecurrenceMonthDay,
		"recurrence_weekdays":   schedule.RecurrenceWeekdays,
		"recurrence_month_days": schedule.RecurrenceMonthDays,
	}
}

func toScheduleResponse(item model.WorkSchedule) scheduleResponse.WorkSchedule {
	fallbackWeekday := 1
	fallbackMonthDay := 1
	if date, err := parseScheduleDate(item.ScheduleDate); err == nil {
		fallbackWeekday = weekdayFromDate(date)
		fallbackMonthDay = date.Day()
	}
	weekdays := decodeRecurrenceValues(item.RecurrenceWeekdays, item.RecurrenceWeekday, fallbackWeekday, 1, 7)
	monthDays := decodeRecurrenceValues(item.RecurrenceMonthDays, item.RecurrenceMonthDay, fallbackMonthDay, 1, 31)
	return scheduleResponse.WorkSchedule{
		ID:    item.ID,
		Title: item.Title,
		Date:  item.ScheduleDate,
		Time:  item.ScheduleTime,
		Type:  item.Type,
		Note:  item.Note,
		Recurrence: scheduleResponse.Recurrence{
			Enabled:   item.RecurrenceEnabled,
			Mode:      item.RecurrenceMode,
			Weekdays:  weekdays,
			MonthDays: monthDays,
			Weekday:   weekdays[0],
			MonthDay:  monthDays[0],
		},
		CreatedAt: item.CreatedAt,
		UpdatedAt: item.UpdatedAt,
	}
}

func normalizeRecurrenceValues(values []int, legacyValue, fallbackValue, minValue, maxValue int) []int {
	selected := make([]bool, maxValue+1)
	if len(values) == 0 {
		values = []int{legacyValue}
	}
	for _, value := range values {
		if value >= minValue && value <= maxValue {
			selected[value] = true
		}
	}

	normalized := make([]int, 0, len(values))
	for value := minValue; value <= maxValue; value++ {
		if selected[value] {
			normalized = append(normalized, value)
		}
	}
	if len(normalized) > 0 {
		return normalized
	}
	if fallbackValue < minValue || fallbackValue > maxValue {
		fallbackValue = minValue
	}
	return []int{fallbackValue}
}

func encodeRecurrenceValues(values []int) string {
	encoded, _ := json.Marshal(values)
	return string(encoded)
}

func decodeRecurrenceValues(raw string, legacyValue, fallbackValue, minValue, maxValue int) []int {
	var values []int
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &values)
	}
	return normalizeRecurrenceValues(values, legacyValue, fallbackValue, minValue, maxValue)
}

func containsRecurrenceValue(values []int, target int) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func parseScheduleDate(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	date, err := time.ParseInLocation("2006-01-02", value, time.Local)
	if err != nil || date.Format("2006-01-02") != value {
		return time.Time{}, errors.New("日期格式不正确")
	}
	return date, nil
}

func parseScheduleTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	parsed, err := time.ParseInLocation("15:04", value, time.Local)
	if err != nil || parsed.Format("15:04") != value {
		return time.Time{}, errors.New("时间格式不正确")
	}
	return parsed, nil
}

func startOfDay(value time.Time) time.Time {
	local := value.In(time.Local)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
}

func weekdayFromDate(value time.Time) int {
	weekday := int(value.Weekday())
	if weekday == 0 {
		return 7
	}
	return weekday
}

func occurrenceAt(schedule model.WorkSchedule, day time.Time) (time.Time, bool) {
	startDate, err := parseScheduleDate(schedule.ScheduleDate)
	if err != nil || day.Before(startOfDay(startDate)) {
		return time.Time{}, false
	}
	if !schedule.RecurrenceEnabled && !day.Equal(startOfDay(startDate)) {
		return time.Time{}, false
	}
	if schedule.RecurrenceEnabled {
		switch schedule.RecurrenceMode {
		case model.RecurrenceDaily:
		case model.RecurrenceMonthly:
			monthDays := decodeRecurrenceValues(
				schedule.RecurrenceMonthDays,
				schedule.RecurrenceMonthDay,
				startDate.Day(),
				1,
				31,
			)
			if !containsRecurrenceValue(monthDays, day.Day()) {
				return time.Time{}, false
			}
		default:
			weekdays := decodeRecurrenceValues(
				schedule.RecurrenceWeekdays,
				schedule.RecurrenceWeekday,
				weekdayFromDate(startDate),
				1,
				7,
			)
			if !containsRecurrenceValue(weekdays, weekdayFromDate(day)) {
				return time.Time{}, false
			}
		}
	}

	parsedTime, err := parseScheduleTime(schedule.ScheduleTime)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day(), parsedTime.Hour(), parsedTime.Minute(), 0, 0, time.Local), true
}

func reminderContent(schedule model.WorkSchedule) string {
	if schedule.Note != "" {
		return schedule.Note
	}
	return fmt.Sprintf("日程已到设定时间（%s），请及时处理。", schedule.ScheduleTime)
}
