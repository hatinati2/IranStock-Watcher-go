package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
)

const (
	workerInterval = 2 * time.Second
	sendSpacing    = 3100 * time.Millisecond
	claimLease     = 2 * time.Minute
	batchSize      = 5
	maxAttempts    = 12
)

type Worker struct {
	store  *storage.Store
	client *Client
	logger *slog.Logger
	now    func() time.Time
}

type CycleResult struct {
	Claimed int
	Sent    int
	Retried int
	Failed  int
}

func NewWorker(store *storage.Store, client *Client, logger *slog.Logger) *Worker {
	if client == nil {
		client = NewClient(nil, "")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{store: store, client: client, logger: logger, now: time.Now}
}

func (w *Worker) Run(ctx context.Context) {
	w.logger.Info("Telegram delivery worker started")
	defer w.logger.Info("Telegram delivery worker stopped")

	if _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
		w.logger.Warn("initial Telegram delivery cycle failed", "error", err)
	}
	ticker := time.NewTicker(workerInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
				w.logger.Warn("Telegram delivery cycle failed", "error", err)
			}
		}
	}
}

func (w *Worker) RunOnce(ctx context.Context) (result CycleResult, cycleErr error) {
	lastError := ""
	defer func() {
		if cycleErr != nil {
			lastError = cycleErr.Error()
		}
		updateCtx := ctx
		cancel := func() {}
		if ctx.Err() != nil {
			updateCtx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		}
		defer cancel()
		if len(lastError) > 500 {
			lastError = lastError[:500]
		}
		if err := w.store.SetState(updateCtx, "telegram_last_error", lastError); err != nil {
			cycleErr = errors.Join(cycleErr, fmt.Errorf("persist Telegram worker status: %w", err))
		}
	}()
	settings, err := w.store.Settings(ctx)
	if err != nil {
		return CycleResult{}, err
	}
	token := strings.TrimSpace(settings["telegram_token"])
	if token == "" {
		return CycleResult{}, nil
	}

	items, err := w.store.ClaimDueDeliveries(ctx, w.now(), claimLease, batchSize)
	if err != nil {
		return CycleResult{}, err
	}
	result := CycleResult{Claimed: len(items)}
	for index, item := range items {
		if ctx.Err() != nil {
			w.releaseUnprocessed(items[index:], ctx.Err())
			break
		}

		sendErr := w.client.SendMessage(ctx, token, item.Destination, item.Message)
		now := w.now()
		if sendErr == nil {
			if err := w.store.MarkDeliverySent(ctx, item.ID, now); err != nil {
				return result, err
			}
			result.Sent++
			w.logger.Info("Telegram delivery sent",
				"delivery_id", item.ID, "source", item.Message.Source, "symbol", item.Message.Symbol)
		} else {
			lastError = sendErr.Error()
			apiErr := new(APIError)
			permanent := !errors.As(sendErr, &apiErr) || !apiErr.Temporary() || item.Attempts >= maxAttempts
			retryAt := now.Add(retryDelay(item.Attempts))
			if errors.As(sendErr, &apiErr) && apiErr.RetryAfter > 0 {
				retryAt = now.Add(apiErr.RetryAfter)
			}
			if ctx.Err() != nil {
				permanent = false
				retryAt = now.Add(5 * time.Second)
			}
			updateCtx := ctx
			cancel := func() {}
			if ctx.Err() != nil {
				updateCtx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
			}
			updateErr := w.store.ScheduleDeliveryRetry(updateCtx, item.ID, retryAt, sendErr.Error(), permanent)
			cancel()
			if updateErr != nil {
				return result, updateErr
			}
			if permanent {
				result.Failed++
			} else {
				result.Retried++
			}
			w.logger.Warn("Telegram delivery failed",
				"delivery_id", item.ID, "source", item.Message.Source, "symbol", item.Message.Symbol,
				"attempt", item.Attempts, "permanent", permanent, "error", sendErr.Error())
		}

		if index < len(items)-1 {
			if err := sleepContext(ctx, sendSpacing); err != nil {
				w.releaseUnprocessed(items[index+1:], err)
				break
			}
		}
	}
	return result, nil
}

func (w *Worker) releaseUnprocessed(items []storage.Delivery, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, item := range items {
		if err := w.store.ScheduleDeliveryRetry(ctx, item.ID, w.now().Add(5*time.Second), cause.Error(), false); err != nil {
			w.logger.Warn("could not release unprocessed Telegram delivery", "delivery_id", item.ID, "error", err)
		}
	}
}

func retryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	seconds := math.Pow(2, float64(attempt-1)) * 15
	if seconds > 6*60*60 {
		seconds = 6 * 60 * 60
	}
	return time.Duration(seconds) * time.Second
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
