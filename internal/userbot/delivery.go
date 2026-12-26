package userbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const (
	userBotDeliveryPollInterval = 3 * time.Second
	userBotDeliverySendGap      = 700 * time.Millisecond
	userBotDeliveryBatchLimit   = 10
	userBotMembershipRetryDelay = 60 * time.Second
	userBotDeliveryMaxAttempts  = 8
)

type DeliverySummary struct {
	Checked  int
	Sent     int
	Skipped  int
	Retrying int
	Failed   int
}

func (b *Bot) deliveryAPIClient() *API {
	if b.deliveryAPI != nil {
		return b.deliveryAPI
	}
	return b.api
}

func (b *Bot) sendBotMessage(ctx context.Context, api *API, chatID int64, text string, markup *ReplyMarkup) (int64, error) {
	if api == nil {
		api = b.api
	}
	messageID, err := api.SendMessage(ctx, chatID, text, markup)
	status, errorType := "sent", ""
	if err != nil {
		status = "failed"
		errorType = fmt.Sprintf("%T", err)
	}
	if b.store != nil {
		if recordErr := b.store.RecordBotSend(ctx, status, errorType, time.Now()); recordErr != nil {
			// A metrics write must never change whether Telegram's send is retried.
			b.logger.Error("could not record user-bot send statistic", "error", recordErr)
		}
	}
	return messageID, err
}

func (b *Bot) refreshMembershipWithAPI(ctx context.Context, userID int64, api *API) (bool, error) {
	if api == nil {
		api = b.api
	}
	member, err := api.GetChatMember(ctx, b.config.RequiredChannel, userID)
	if err != nil {
		code := 0
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			code = apiErr.Code
		}
		if recordErr := b.store.RecordMembership(ctx, userID, b.config.RequiredChannel, "error", false, 0, code); recordErr != nil {
			return false, fmt.Errorf("Telegram membership check failed and its result could not be stored: %v; %w", err, recordErr)
		}
		return false, err
	}
	status := strings.ToLower(strings.TrimSpace(member.Status))
	isMember := status == "creator" || status == "administrator" || status == "member" ||
		(status == "restricted" && member.IsMember)
	validUntil := float64(0)
	if isMember {
		validUntil = float64(time.Now().Add(membershipCacheDuration).Unix())
	}
	if err := b.store.RecordMembership(ctx, userID, b.config.RequiredChannel, status, isMember, validUntil, 0); err != nil {
		return false, fmt.Errorf("record checked user-bot membership: %w", err)
	}
	return isMember, nil
}

func notificationText(message PendingDelivery) string {
	var text string
	if message.Source == "codal" {
		text = "📊 اطلاعیه جدید کدال\n" +
			"نماد: " + message.Symbol + "\n" +
			"زمان: " + message.PublishedAt + "\n" +
			"عنوان: " + message.Title + "\n" +
			"لینک: " + message.URL
	} else {
		text = "🔔 پیام جدید ناظر TSETMC\n" +
			"نماد: " + message.Symbol + "\n" +
			"زمان: " + message.PublishedAt + "\n" +
			"عنوان: " + message.Title + "\n\n" +
			message.Body
	}
	return truncateRunes(text, 3900)
}

func deliveryErrorCode(err error) (int, time.Duration, bool) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		// Network/client errors without a Telegram error code are transient.
		return 0, 0, true
	}
	code := apiErr.Code
	retryAfter := apiErr.RetryAfter
	transient := code == 0 || code == 429 || (code >= 500 && code <= 599)
	return code, retryAfter, transient
}

func deliveryRetryDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		delay := time.Duration(int64(retryAfter.Seconds())) * time.Second
		if delay < time.Second {
			return time.Second
		}
		return delay
	}
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 9 {
		attempt = 9
	}
	delay := time.Second * time.Duration(1<<attempt)
	if delay > 15*time.Minute {
		return 15 * time.Minute
	}
	return delay
}

func (b *Bot) DispatchPending(ctx context.Context, limit int) (DeliverySummary, error) {
	b.deliveryMu.Lock()
	defer b.deliveryMu.Unlock()

	summary := DeliverySummary{}
	now := time.Now()
	expired, err := b.store.ExpireStaleDeliveries(ctx, now)
	if err != nil {
		return summary, err
	}
	if expired > 0 {
		b.logger.Warn("stale user-bot deliveries suppressed", "count", expired)
	}
	deliveries, err := b.store.GetPendingDeliveries(ctx, limit, now)
	if err != nil {
		return summary, err
	}
	api := b.deliveryAPIClient()
	for _, item := range deliveries {
		if ctx.Err() != nil {
			break
		}
		summary.Checked++
		correlationID := fmt.Sprintf("delivery-%d", item.DeliveryID)
		hasAccess, accessErr := b.store.HasValidMembership(
			ctx, item.TelegramUserID, b.config.RequiredChannel, float64(time.Now().Unix()),
		)
		if accessErr != nil {
			return summary, accessErr
		}
		if !hasAccess {
			member, membershipErr := b.refreshMembershipWithAPI(ctx, item.TelegramUserID, api)
			if membershipErr != nil {
				status, attempts, retryErr := b.store.RetryDelivery(
					ctx, item.DeliveryID,
					"Membership verification temporarily unavailable.",
					userBotMembershipRetryDelay, userBotDeliveryMaxAttempts, time.Now(),
				)
				if retryErr != nil {
					return summary, retryErr
				}
				if status == "pending" {
					summary.Retrying++
				} else {
					summary.Failed++
				}
				b.logger.Warn("user-bot membership check deferred",
					"delivery_id", item.DeliveryID,
					"correlation_id", correlationID,
					"status", status,
					"attempt", attempts,
					"retry_delay_seconds", int(userBotMembershipRetryDelay.Seconds()),
					"error_type", fmt.Sprintf("%T", membershipErr))
				continue
			}
			if !member {
				if err := b.store.MarkDeliverySkipped(
					ctx, item.DeliveryID, "Required channel membership not verified.",
				); err != nil {
					return summary, err
				}
				summary.Skipped++
				b.logger.Warn("user-bot delivery skipped; channel membership is required",
					"delivery_id", item.DeliveryID,
					"correlation_id", correlationID,
					"user", maskUserID(item.TelegramUserID))
				continue
			}
		}

		_, sendErr := api.SendMessage(ctx, item.ChatID, notificationText(item), nil)
		if sendErr != nil {
			errorCode, retryAfter, transient := deliveryErrorCode(sendErr)
			attempt := item.Attempts + 1
			delay := deliveryRetryDelay(attempt, retryAfter)
			maxAttempts := 1
			if transient {
				maxAttempts = userBotDeliveryMaxAttempts
			}
			errorLabel := fmt.Sprintf("Telegram delivery error (%d).", errorCode)
			if errorCode == 0 {
				errorLabel = fmt.Sprintf("Telegram delivery error (%T).", sendErr)
			}
			status, attempts, retryErr := b.store.RetryDelivery(
				ctx, item.DeliveryID, errorLabel, delay, maxAttempts, time.Now(),
			)
			if retryErr != nil {
				return summary, retryErr
			}
			if status == "pending" {
				summary.Retrying++
			} else {
				summary.Failed++
			}
			b.logger.Error("user-bot Telegram delivery failed",
				"delivery_id", item.DeliveryID,
				"correlation_id", correlationID,
				"user", maskUserID(item.TelegramUserID),
				"status", status,
				"attempt", attempts,
				"retry_delay_seconds", delay.Seconds(),
				"error_code", errorCode,
				"error_type", fmt.Sprintf("%T", sendErr))
			continue
		}

		// Persist success before pacing the next request, so shutdown cannot
		// leave a message already accepted by Telegram queued for a duplicate.
		if err := b.store.MarkDeliverySent(ctx, item.DeliveryID, time.Now()); err != nil {
			return summary, err
		}
		summary.Sent++
		b.logger.Info("user-bot Telegram delivery sent",
			"delivery_id", item.DeliveryID,
			"correlation_id", correlationID,
			"user", maskUserID(item.TelegramUserID),
			"source", item.Source,
			"symbol", item.Symbol)
		if !waitContext(ctx, userBotDeliverySendGap) {
			break
		}
	}

	if summary.Checked > 0 || expired > 0 {
		level := slog.LevelInfo
		if summary.Failed > 0 {
			level = slog.LevelWarn
		}
		b.logger.Log(ctx, level, "user-bot delivery dispatch cycle completed",
			"checked", summary.Checked,
			"sent", summary.Sent,
			"skipped", summary.Skipped,
			"retrying", summary.Retrying,
			"failed", summary.Failed,
			"expired", expired)
	}
	return summary, nil
}

func (b *Bot) runDeliveryWorker(ctx context.Context) {
	b.logger.Info("independent user-bot delivery worker started")
	defer b.logger.Info("independent user-bot delivery worker stopped")
	for ctx.Err() == nil {
		if _, err := b.DispatchPending(ctx, userBotDeliveryBatchLimit); err != nil && ctx.Err() == nil {
			b.logger.Error("user-bot delivery dispatch cycle failed", "error_type", fmt.Sprintf("%T", err))
		}
		if _, err := b.DispatchManualBroadcasts(ctx, 5); err != nil && ctx.Err() == nil {
			b.logger.Error("user-bot manual broadcast dispatch cycle failed", "error_type", fmt.Sprintf("%T", err))
		}
		if !waitContext(ctx, userBotDeliveryPollInterval) {
			return
		}
	}
}

func maskUserID(userID int64) string {
	value := fmt.Sprintf("%d", userID)
	if len(value) <= 4 {
		return "***"
	}
	return "***" + value[len(value)-4:]
}


type ManualBroadcastSummary struct {
	Checked  int
	Sent     int
	Retrying int
	Failed   int
}

func (b *Bot) DispatchManualBroadcasts(ctx context.Context, limit int) (ManualBroadcastSummary, error) {
	b.deliveryMu.Lock()
	defer b.deliveryMu.Unlock()

	summary := ManualBroadcastSummary{}
	deliveries, err := b.store.GetPendingManualBroadcastDeliveries(ctx, limit, time.Now())
	if err != nil {
		return summary, err
	}
	api := b.deliveryAPIClient()
	for _, item := range deliveries {
		if ctx.Err() != nil {
			break
		}
		summary.Checked++
		correlationID := fmt.Sprintf("manual-broadcast-%d-%d", item.BroadcastID, item.DeliveryID)
		_, sendErr := api.SendMessage(ctx, item.ChatID, item.Message, nil)
		if sendErr != nil {
			errorCode, retryAfter, transient := deliveryErrorCode(sendErr)
			attempt := item.Attempts + 1
			delay := deliveryRetryDelay(attempt, retryAfter)
			maxAttempts := 1
			if transient {
				maxAttempts = userBotDeliveryMaxAttempts
			}
			errorLabel := fmt.Sprintf("Telegram manual broadcast error (%d).", errorCode)
			if errorCode == 0 {
				errorLabel = fmt.Sprintf("Telegram manual broadcast error (%T).", sendErr)
			}
			status, attempts, retryErr := b.store.RetryManualBroadcastDelivery(
				ctx, item.DeliveryID, errorLabel, delay, maxAttempts, time.Now(),
			)
			if retryErr != nil {
				return summary, retryErr
			}
			if status == "pending" {
				summary.Retrying++
			} else if status == "failed" {
				summary.Failed++
			}
			level := slog.LevelWarn
			if status == "failed" {
				level = slog.LevelError
			}
			b.logger.Log(ctx, level, "user-bot manual broadcast delivery failed",
				"broadcast_id", item.BroadcastID,
				"delivery_id", item.DeliveryID,
				"correlation_id", correlationID,
				"user", maskUserID(item.TelegramUserID),
				"status", status,
				"attempt", attempts,
				"retry_delay_seconds", delay.Seconds(),
				"error_code", errorCode,
				"error_type", fmt.Sprintf("%T", sendErr))
		} else {
			marked, markErr := b.store.MarkManualBroadcastDeliverySent(ctx, item.DeliveryID, time.Now())
			if markErr != nil {
				return summary, markErr
			}
			if marked {
				summary.Sent++
				b.logger.Info("user-bot manual broadcast delivery sent",
					"broadcast_id", item.BroadcastID,
					"delivery_id", item.DeliveryID,
					"correlation_id", correlationID,
					"user", maskUserID(item.TelegramUserID))
			}
			if !waitContext(ctx, userBotDeliverySendGap) {
				break
			}
		}
	}
	if summary.Checked > 0 {
		level := slog.LevelInfo
		if summary.Failed > 0 {
			level = slog.LevelWarn
		}
		b.logger.Log(ctx, level, "user-bot manual broadcast dispatch cycle completed",
			"checked", summary.Checked,
			"sent", summary.Sent,
			"retrying", summary.Retrying,
			"failed", summary.Failed)
	}
	return summary, nil
}
