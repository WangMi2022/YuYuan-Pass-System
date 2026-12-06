package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/WangMi2022/mit-assets-admin/server/global"
	"github.com/WangMi2022/mit-assets-admin/server/model/system"
	announcementService "github.com/WangMi2022/mit-assets-admin/server/plugin/announcement/service"
	"github.com/WangMi2022/mit-assets-admin/server/plugin/smart/model"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	reportDeliveryChannelInApp      = "in_app"
	reportDeliveryChannelEmail      = "email"
	reportDeliveryChannelManualMail = "email_manual"

	reportDeliverySending = "sending"
	reportDeliverySent    = "sent"
	reportDeliveryFailed  = "failed"

	reportDeliveryRetryDelay  = 10 * time.Minute
	reportDeliveryMaxAttempts = 3
)

var reportWorkerOnce sync.Once

// StartReportWorker sends enabled subscriptions once they are due on the
// server's local day. Claims prevent overlapping attempts before the lease
// expires; an SMTP outcome lost before recording it may lead to a resend.
func StartReportWorker() {
	reportWorkerOnce.Do(func() {
		if global.MAA_Timer == nil {
			global.MAA_LOG.Warn("定时任务服务不可用，跳过智能日报发送任务")
			return
		}
		if _, err := global.MAA_Timer.AddTaskByFuncWithSecond(
			"SmartDailyReportDelivery", "0 * * * * *", dispatchReports, "智能日报订阅发送",
		); err != nil {
			global.MAA_LOG.Error("注册智能日报发送任务失败", zap.Error(err))
			return
		}
		go dispatchReports()
	})
}

func dispatchReports() {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := dispatchDueReports(ctx, time.Now()); err != nil {
		global.MAA_LOG.Error("处理智能日报订阅失败", zap.Error(err))
	}
}

type scheduledReportRow struct {
	UserID      uint
	AuthorityID uint
	Email       string
	Channels    string
	ReportID    uint
	Channel     string
	Status      string
	RetryCount  int
	LastAttempt *time.Time
}

func dispatchDueReports(ctx context.Context, now time.Time) error {
	// Read the day's channel states with the active subscriptions. Completed
	// subscriptions don't need per-user lookups or report regeneration.
	start, _ := reportDayRange(now)
	var rows []scheduledReportRow
	if err := global.MAA_DB.WithContext(ctx).Table("smart_report_subscriptions AS s").
		Select("s.user_id, u.authority_id, u.email, s.channels, r.id AS report_id, d.channel, d.status, d.retry_count, d.last_attempt").
		Joins("JOIN sys_users AS u ON u.id = s.user_id AND u.deleted_at IS NULL AND u.enable = 1").
		Joins("LEFT JOIN smart_daily_reports AS r ON r.user_id = s.user_id AND r.authority_id = u.authority_id AND r.report_date = ? AND r.deleted_at IS NULL", start).
		Joins("LEFT JOIN smart_report_deliveries AS d ON d.report_id = r.id AND d.user_id = s.user_id AND d.channel IN ? AND d.deleted_at IS NULL", []string{reportDeliveryChannelInApp, reportDeliveryChannelEmail}).
		Where("s.deleted_at IS NULL AND s.enabled = ? AND s.delivery_time <= ?", true, now.Format("15:04")).
		Order("s.delivery_time ASC, s.id ASC").Scan(&rows).Error; err != nil {
		return err
	}
	for i := 0; i < len(rows); {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := i + 1
		for end < len(rows) && rows[end].UserID == rows[i].UserID {
			end++
		}
		if err := deliverSubscription(ctx, rows[i:end], now); err != nil && global.MAA_LOG != nil {
			global.MAA_LOG.Warn("发送智能日报失败", zap.Uint("userID", rows[i].UserID), zap.Error(err))
		}
		i = end
	}
	return ctx.Err()
}

func deliverSubscription(ctx context.Context, rows []scheduledReportRow, now time.Time) error {
	subscription := rows[0]
	byChannel := make(map[string]scheduledReportRow, len(rows))
	for _, row := range rows {
		if row.Channel != "" {
			byChannel[row.Channel] = row
		}
	}
	var due []string
	for _, channel := range strings.Split(subscription.Channels, ",") {
		channel = strings.TrimSpace(channel)
		if channel == "" {
			continue
		}
		delivery, found := byChannel[channel]
		fresh := delivery.LastAttempt != nil && delivery.LastAttempt.After(now.Add(-reportDeliveryRetryDelay))
		if !found || (!fresh && (delivery.Status == reportDeliverySending ||
			delivery.Status == reportDeliveryFailed && delivery.RetryCount < reportDeliveryMaxAttempts)) {
			due = append(due, channel)
		}
	}
	if len(due) == 0 {
		return nil
	}

	var report model.SmartDailyReport
	if len(byChannel) == 0 {
		// Generate the current day's snapshot when the subscription first sends,
		// even if a user has generated a report earlier that day.
		var err error
		report, err = Smart.generateReportAt(ctx, subscription.UserID, subscription.AuthorityID, now)
		if err != nil {
			return err
		}
	} else if err := global.MAA_DB.WithContext(ctx).First(&report, subscription.ReportID).Error; err != nil {
		return err
	}
	var user system.SysUser
	user.ID, user.Email = subscription.UserID, subscription.Email
	var deliveryErr error
	for _, channel := range due {
		if err := deliverChannel(ctx, user, report, channel, now); err != nil {
			deliveryErr = errors.Join(deliveryErr, fmt.Errorf("%s: %w", channel, err))
		}
	}
	return deliveryErr
}

func claimReportDelivery(ctx context.Context, userID, reportID uint, channel string, now time.Time) (model.SmartReportDelivery, bool, error) {
	db := global.MAA_DB.WithContext(ctx)
	var delivery model.SmartReportDelivery
	err := db.Where("user_id = ? AND report_id = ? AND channel = ?", userID, reportID, channel).First(&delivery).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		delivery = model.SmartReportDelivery{UserID: userID, ReportID: reportID, Channel: channel, Status: reportDeliverySending, RetryCount: 1, LastAttempt: &now}
		insert := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "report_id"}, {Name: "channel"}},
			DoNothing: true,
		}).Create(&delivery)
		return delivery, insert.RowsAffected == 1, insert.Error
	}
	if err != nil || (delivery.Status != reportDeliveryFailed && delivery.Status != reportDeliverySending) {
		return delivery, false, err
	}

	// Compare the observed attempt as well as status. A late contender must
	// not renew a claim already taken over by a different worker.
	claim := db.Model(&model.SmartReportDelivery{}).
		Where("id = ? AND status = ? AND retry_count = ?", delivery.ID, delivery.Status, delivery.RetryCount)
	manual := channel == reportDeliveryChannelManualMail
	if !manual || delivery.Status == reportDeliverySending {
		claim = claim.Where("last_attempt IS NULL OR last_attempt <= ?", now.Add(-reportDeliveryRetryDelay))
	}
	if !manual && delivery.RetryCount >= reportDeliveryMaxAttempts {
		if delivery.Status == reportDeliverySending {
			err = claim.Updates(map[string]any{"status": reportDeliveryFailed, "error": "智能日报投递超时，已达尝试上限", "sent_at": nil}).Error
		}
		return delivery, false, err
	}
	result := claim.Updates(map[string]any{"status": reportDeliverySending, "retry_count": gorm.Expr("retry_count + 1"), "last_attempt": now, "error": "", "sent_at": nil})
	delivery.RetryCount++
	return delivery, result.RowsAffected == 1, result.Error
}

func deliverChannel(ctx context.Context, user system.SysUser, report model.SmartDailyReport, channel string, now time.Time) error {
	delivery, claimed, err := claimReportDelivery(ctx, user.ID, report.ID, channel, now)
	if err != nil || !claimed {
		return err
	}

	var sendErr error
	switch channel {
	case reportDeliveryChannelInApp:
		announcementService.NotificationHub.PublishToUser(user.ID, announcementService.NotificationEvent{ID: report.ID, Title: "智能日报已生成", Kind: "smart_daily_report"})
	case reportDeliveryChannelEmail:
		if strings.TrimSpace(user.Email) == "" {
			sendErr = errors.New("用户未配置邮箱")
		} else {
			sendErr = sendReportToMailbox(user.Email, smartDailyReportEmailMessage(report))
		}
	case reportDeliveryChannelManualMail:
		sendErr = sendReportToSystemInbox(smartDailyReportEmailMessage(report))
	default:
		sendErr = fmt.Errorf("不支持的日报渠道: %s", channel)
	}

	// The attempt number fences both outcomes: an expired sender cannot mark
	// a newer claim sent or failed. Persist the outcome even if the dispatch
	// tick expired during SMTP, with a separate short deadline for this write.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	updates := map[string]any{"status": reportDeliverySent, "error": "", "sent_at": now}
	if sendErr != nil {
		message := []rune(sendErr.Error())
		if len(message) > 500 {
			message = message[:500]
		}
		updates = map[string]any{"status": reportDeliveryFailed, "error": string(message), "sent_at": nil}
	}
	finishErr := global.MAA_DB.WithContext(finishCtx).Model(&model.SmartReportDelivery{}).
		Where("id = ? AND status = ? AND retry_count = ?", delivery.ID, reportDeliverySending, delivery.RetryCount).
		Updates(updates).Error
	return errors.Join(sendErr, finishErr)
}
