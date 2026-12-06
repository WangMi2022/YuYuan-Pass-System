package service

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/model/system"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"github.com/WangMi2022/mit-assets-admin/server/service/reportemail"
	"gorm.io/gorm"
)

func TestSaveSubscriptionPersistsExplicitFalse(t *testing.T) {
	setupSmartTestDB(t)

	defaults, err := Smart.Subscription(1)
	if err != nil || !defaults.Enabled || defaults.DeliveryTime != "09:00" || defaults.Channels != "in_app" {
		t.Fatalf("subscription defaults = %+v, %v", defaults, err)
	}
	for _, userID := range []uint{1, 2} { // update existing; insert disabled
		saved, err := Smart.SaveSubscription(userID, model.SmartReportSubscription{Enabled: false, Channels: "in_app"})
		if err != nil || saved.Enabled || saved.DeliveryTime != "09:00" {
			t.Errorf("disable user %d: saved = %+v, %v", userID, saved, err)
		}
		loaded, err := Smart.Subscription(userID)
		if err != nil || loaded.Enabled {
			t.Errorf("reload user %d: loaded = %+v, %v", userID, loaded, err)
		}
	}
}

func TestDispatchDueReportsCatchesUpOnSameLocalDay(t *testing.T) {
	db := setupSmartTestDB(t)
	if err := db.Exec("INSERT INTO sys_users (id, email, authority_id) VALUES (1, 'worker@example.test', 888)").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := Smart.SaveSubscription(1, model.SmartReportSubscription{Enabled: true, DeliveryTime: "00:10", Channels: "email"}); err != nil {
		t.Fatal(err)
	}
	previousSender := sendReportToMailbox
	t.Cleanup(func() { sendReportToMailbox = previousSender })
	sends := 0
	sendReportToMailbox = func(to string, message reportemail.Message) error {
		sends++
		if to != "worker@example.test" || !strings.Contains(message.Subject, "2026-09-08") {
			t.Errorf("send to %q, subject %q; want user's email and the scheduled local date", to, message.Subject)
		}
		return nil
	}
	localMorning := time.Date(2026, time.September, 8, 0, 5, 0, 0, time.FixedZone("UTC+08", 8*60*60))
	runReportTick(t, localMorning)
	if sends != 0 {
		t.Fatalf("sent %d reports before the local due time", sends)
	}
	// No worker ran at 00:10; it starts at 00:17. The UTC date is still yesterday.
	due := localMorning.Add(12 * time.Minute)
	runReportTick(t, due)
	runReportTick(t, due.Add(time.Minute))
	if sends != 1 {
		t.Fatalf("same-day catch-up across consecutive ticks made %d sends; want 1", sends)
	}
	reports, _, err := Smart.Reports(1, 888, ReportListInput{})
	if err != nil || len(reports) != 1 || !reports[0].GeneratedAt.Equal(due) {
		t.Fatalf("completed delivery was regenerated: reports = %+v, err = %v", reports, err)
	}
}

func TestDispatchDueReportsSkipsInactiveAndDisabledSubscriptions(t *testing.T) {
	db := setupSmartTestDB(t)
	for userID := uint(1); userID <= 4; userID++ {
		createReportTestSubscription(t, db, userID)
	}
	if err := db.Exec("UPDATE sys_users SET enable = 2 WHERE id = 2").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE sys_users SET deleted_at = '2026-09-07' WHERE id = 3").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := Smart.SaveSubscription(4, model.SmartReportSubscription{Enabled: false, Channels: "email"}); err != nil {
		t.Fatal(err)
	}
	previousSender := sendReportToMailbox
	t.Cleanup(func() { sendReportToMailbox = previousSender })
	sends := 0
	sendReportToMailbox = func(string, reportemail.Message) error { sends++; return nil }

	runReportTick(t, time.Date(2026, time.September, 8, 9, 17, 0, 0, time.UTC))
	rows, err := Smart.Deliveries(1, 30)
	if err != nil || len(rows) != 1 || sends != 1 {
		t.Fatalf("active subscriber delivery = %+v, sends = %d, query err = %v", rows, sends, err)
	}
}

func TestConcurrentFirstDeliveryStartsOnlyOneSend(t *testing.T) {
	db := setupSmartTestDB(t)
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1) // Serialize SQLite writes, not the two workers' initial reads.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var creators atomic.Int32
	bothCreating := make(chan struct{})
	if err := db.Callback().Create().Before("gorm:begin_transaction").Register("test:concurrent_report_claim", func(tx *gorm.DB) {
		if tx.Statement.Table != "smart_report_deliveries" {
			return
		}
		if creators.Add(1) == 2 {
			close(bothCreating)
		}
		select {
		case <-bothCreating:
		case <-ctx.Done():
			_ = tx.AddError(ctx.Err())
		}
	}); err != nil {
		t.Fatal(err)
	}
	previousSender := sendReportToMailbox
	t.Cleanup(func() { sendReportToMailbox = previousSender })
	var sends atomic.Int32
	sendReportToMailbox = func(string, reportemail.Message) error { sends.Add(1); return nil }

	var user system.SysUser
	user.ID, user.Email = 1, "worker@example.test"
	report := model.SmartDailyReport{Summary: "日报测试内容"}
	report.ID = 1
	now := time.Date(2026, time.September, 8, 9, 17, 0, 0, time.UTC)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- deliverChannel(ctx, user, report, "email", now) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	rows, err := Smart.Deliveries(user.ID, 30)
	if err != nil || len(rows) != 1 || rows[0].Status != "sent" || rows[0].RetryCount != 1 || creators.Load() != 2 || sends.Load() != 1 {
		t.Fatalf("concurrent delivery = %+v, creates = %d, sends = %d, query err = %v", rows, creators.Load(), sends.Load(), err)
	}
}

func TestDispatchDueReportsRetriesBeforeDeliveryExists(t *testing.T) {
	for _, unavailable := range []string{"smart_daily_reports", "smart_report_deliveries"} {
		t.Run(unavailable, func(t *testing.T) {
			db := setupSmartTestDB(t)
			createReportTestSubscription(t, db, 1)
			failed := false
			if err := db.Callback().Create().Before("gorm:create").Register("test:fail_first_report_write", func(tx *gorm.DB) {
				if tx.Statement.Table == unavailable && !failed {
					failed = true
					_ = tx.AddError(errors.New("temporary database write failure"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			previousSender := sendReportToMailbox
			t.Cleanup(func() { sendReportToMailbox = previousSender })
			sends := 0
			sendReportToMailbox = func(string, reportemail.Message) error { sends++; return nil }

			now := time.Date(2026, time.September, 8, 9, 17, 0, 0, time.UTC)
			runReportTick(t, now)
			rows, err := Smart.Deliveries(1, 30)
			if err != nil || !failed || len(rows) != 0 || sends != 0 {
				t.Fatalf("first tick: failure injected = %t, delivery rows = %+v, sends = %d, query err = %v", failed, rows, sends, err)
			}
			runReportTick(t, now.Add(time.Minute))
			runReportTick(t, now.Add(2*time.Minute))
			rows, err = Smart.Deliveries(1, 30)
			if err != nil || len(rows) != 1 || rows[0].Status != "sent" || sends != 1 {
				t.Fatalf("recovered delivery = %+v, sends = %d, query err = %v", rows, sends, err)
			}
		})
	}
}

func TestDispatchDueReportsRecoversStaleSendingWithinAttemptLimit(t *testing.T) {
	db := setupSmartTestDB(t)
	now := time.Date(2026, time.September, 8, 9, 17, 0, 0, time.UTC)
	for _, seed := range []struct {
		userID, attempts int
		dayOffset        int
	}{{1, 1, 0}, {2, 3, 0}, {3, 1, -1}} {
		createReportTestSubscription(t, db, uint(seed.userID))
		report := model.SmartDailyReport{
			UserID: uint(seed.userID), AuthorityID: 888, ReportDate: time.Date(2026, time.September, 8+seed.dayOffset, 0, 0, 0, 0, time.UTC),
			GeneratedAt: now.AddDate(0, 0, seed.dayOffset), Summary: "日报测试内容",
		}
		if err := db.Create(&report).Error; err != nil {
			t.Fatal(err)
		}
		lastTry := report.GeneratedAt.Add(-11 * time.Minute)
		delivery := model.SmartReportDelivery{UserID: report.UserID, ReportID: report.ID, Channel: "email", Status: "sending", RetryCount: seed.attempts, LastAttempt: &lastTry}
		if err := db.Create(&delivery).Error; err != nil {
			t.Fatal(err)
		}
	}
	previousSender := sendReportToMailbox
	t.Cleanup(func() { sendReportToMailbox = previousSender })
	sends := 0
	sendReportToMailbox = func(_ string, message reportemail.Message) error {
		sends++
		if !strings.HasSuffix(message.Subject, "2026-09-08") {
			t.Errorf("sent different day's report: %q", message.Subject)
		}
		return errors.New("SMTP temporarily unavailable")
	}
	// User 1 reclaims a stale lease, user 2 is already at the cap, and user 3
	// starts a new report today rather than delivering the prior day's report.
	runReportTick(t, now)
	if sends != 2 {
		t.Fatalf("due tick made %d sends, want 2", sends)
	}
	runReportTick(t, now.Add(time.Minute))
	if sends != 2 {
		t.Fatalf("retry bypassed cooldown: got %d sends, want 2", sends)
	}
	runReportTick(t, now.Add(10*time.Minute))
	runReportTick(t, now.Add(20*time.Minute))
	runReportTick(t, now.Add(30*time.Minute))
	if sends != 5 {
		t.Fatalf("attempt cap: got %d sends, want 5 (2 for user 1 and 3 for user 3)", sends)
	}
	for _, userID := range []uint{1, 2} {
		rows, err := Smart.Deliveries(userID, 30)
		if err != nil || len(rows) != 1 || rows[0].Status != "failed" || rows[0].RetryCount != 3 {
			t.Errorf("user %d: deliveries = %+v, %v; want one failed delivery at the attempt cap", userID, rows, err)
		}
	}
	rows, err := Smart.Deliveries(3, 30)
	if err != nil || len(rows) != 2 {
		t.Fatalf("user 3 has deliveries = %+v, %v; want independent daily records", rows, err)
	}
	for _, row := range rows {
		if row.LastAttempt.Before(now) && (row.Status != "sending" || row.RetryCount != 1) {
			t.Errorf("previous day's delivery was changed: %+v", row)
		}
	}
}

func createReportTestSubscription(t *testing.T, db *gorm.DB, userID uint) {
	t.Helper()
	if err := db.Exec("INSERT INTO sys_users (id, email, authority_id) VALUES (?, 'worker@example.test', 888)", userID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := Smart.SaveSubscription(userID, model.SmartReportSubscription{Enabled: true, DeliveryTime: "09:00", Channels: "email"}); err != nil {
		t.Fatal(err)
	}
}

func runReportTick(t *testing.T, now time.Time) {
	t.Helper()
	if err := dispatchDueReports(t.Context(), now); err != nil {
		t.Fatal(err)
	}
}

func TestReclaimedDeliveryIgnoresOlderAttemptCompletion(t *testing.T) {
	setupSmartTestDB(t)
	var user system.SysUser
	user.ID, user.Email = 1, "worker@example.test"
	report := model.SmartDailyReport{Summary: "日报测试内容"}
	report.ID = 1
	now := time.Date(2026, time.September, 8, 9, 17, 0, 0, time.UTC)
	ctx := t.Context()
	previousSender := sendReportToMailbox
	t.Cleanup(func() { sendReportToMailbox = previousSender })
	sends := 0
	lateErr := errors.New("first SMTP attempt eventually failed")
	sendReportToMailbox = func(string, reportemail.Message) error {
		sends++
		if sends == 1 {
			// Run the overlapping tick while the first sender still owns a fresh claim.
			if err := deliverChannel(ctx, user, report, "email", now.Add(time.Minute)); err != nil || sends != 1 {
				t.Fatalf("overlapping tick made %d sends, err = %v", sends, err)
			}
			// After the lease expires, the next worker takes over and succeeds.
			if err := deliverChannel(ctx, user, report, "email", now.Add(11*time.Minute)); err != nil || sends != 2 {
				t.Fatalf("reclaim made %d sends, err = %v", sends, err)
			}
			return lateErr
		}
		return nil
	}
	if err := deliverChannel(ctx, user, report, "email", now); !errors.Is(err, lateErr) {
		t.Fatalf("original send error = %v; want %v", err, lateErr)
	}
	rows, err := Smart.Deliveries(user.ID, 30)
	if err != nil || len(rows) != 1 || rows[0].Status != "sent" || rows[0].RetryCount != 2 || rows[0].Error != "" {
		t.Fatalf("delivery after late completion = %+v, %v; want the second attempt's success", rows, err)
	}
}

func TestSendReportEmailDispatchesSmartDailyAndDoesNotRepeatSuccess(t *testing.T) {
	setupSmartTestDB(t)

	previousSender := sendReportToSystemInbox
	t.Cleanup(func() {
		sendReportToSystemInbox = previousSender
	})

	var sendCount int
	sendReportToSystemInbox = func(message reportemail.Message) error {
		sendCount++
		if !strings.Contains(message.Subject, "智能日报") || message.Title != "智能日报" {
			t.Fatalf("unexpected report message: %#v", message)
		}
		if !strings.Contains(message.Subtitle, "生成时间") {
			t.Fatalf("report message is missing generated-at metadata: %#v", message)
		}
		return nil
	}

	input := ReportEmailInput{ReportType: ReportEmailTypeSmartDaily}
	result, err := Smart.SendReportEmail(context.Background(), 1, 888, input)
	if err != nil {
		t.Fatal(err)
	}
	if result.ReportType != ReportEmailTypeSmartDaily || result.ReportID == 0 || result.DeliveryID == 0 || result.Status != "sent" || result.AlreadySent {
		t.Fatalf("unexpected first report delivery: %#v", result)
	}
	if sendCount != 1 {
		t.Fatalf("expected one send, got %d", sendCount)
	}

	second, err := Smart.SendReportEmail(context.Background(), 1, 888, input)
	if err != nil {
		t.Fatal(err)
	}
	if !second.AlreadySent || second.ReportID != result.ReportID || second.DeliveryID != result.DeliveryID || sendCount != 1 {
		t.Fatalf("successful delivery should be idempotent: first=%#v second=%#v sendCount=%d", result, second, sendCount)
	}
}

func TestSendReportEmailRejectsUnknownReportType(t *testing.T) {
	result, err := Smart.SendReportEmail(context.Background(), 1, 888, ReportEmailInput{ReportType: "arbitrary_html"})
	if err == nil || !strings.Contains(err.Error(), "不支持的报告类型") {
		t.Fatalf("expected controlled report-type error, got result=%#v err=%v", result, err)
	}
}

func TestSendReportEmailScopesExplicitReportIDByAuthority(t *testing.T) {
	setupSmartTestDB(t)
	report, err := Smart.GenerateReport(context.Background(), 1, 999)
	if err != nil {
		t.Fatal(err)
	}

	previousSender := sendReportToSystemInbox
	t.Cleanup(func() { sendReportToSystemInbox = previousSender })
	sendReportToSystemInbox = func(reportemail.Message) error {
		t.Fatal("out-of-scope report must not reach the email sender")
		return nil
	}

	_, err = Smart.SendReportEmail(context.Background(), 1, 888, ReportEmailInput{
		ReportType: ReportEmailTypeSmartDaily,
		ReportID:   report.ID,
	})
	if err == nil || !strings.Contains(err.Error(), "无权访问") {
		t.Fatalf("expected authority-scoped report error, got %v", err)
	}
}

func TestSendReportEmailAllowsManualRetryAfterFailure(t *testing.T) {
	setupSmartTestDB(t)

	previousSender := sendReportToSystemInbox
	t.Cleanup(func() { sendReportToSystemInbox = previousSender })
	var attempts int
	sendReportToSystemInbox = func(reportemail.Message) error {
		attempts++
		if attempts == 1 {
			return errors.New("temporary smtp failure")
		}
		return nil
	}

	input := ReportEmailInput{ReportType: ReportEmailTypeSmartDaily}
	if _, err := Smart.SendReportEmail(context.Background(), 1, 888, input); err == nil {
		t.Fatal("expected the first SMTP attempt to fail")
	}
	result, err := Smart.SendReportEmail(context.Background(), 1, 888, input)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "sent" || result.AlreadySent || attempts != 2 {
		t.Fatalf("unexpected retry result=%#v attempts=%d", result, attempts)
	}
}
