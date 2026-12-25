package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestFailedDeliveriesCanBeListedAndManuallyRequeued(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "deliveries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_, _, err = store.EnqueueMessage(ctx, Message{
		Source: "codal", ExternalID: "manual-retry-1", Symbol: "وبملت", Title: "گزارش ماهانه",
	}, []string{"telegram:@market_room"})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimDueDeliveries(ctx, time.Now(), time.Minute, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim delivery: items=%#v err=%v", claimed, err)
	}
	if err := store.ScheduleDeliveryRetry(ctx, claimed[0].ID, time.Now(), "Telegram API error 403: bot is not an administrator", true); err != nil {
		t.Fatal(err)
	}

	failures, err := store.FailedDeliveries(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 || failures[0].ID != claimed[0].ID ||
		failures[0].Destination != "telegram:@market_room" ||
		failures[0].Symbol != "وبملت" || failures[0].Attempts != 1 ||
		failures[0].LastError == "" {
		t.Fatalf("unexpected failure details: %#v", failures)
	}

	retried, err := store.RetryFailedDelivery(ctx, claimed[0].ID)
	if err != nil || !retried {
		t.Fatalf("manual retry = %v, err=%v", retried, err)
	}
	retriedAgain, err := store.RetryFailedDelivery(ctx, claimed[0].ID)
	if err != nil || retriedAgain {
		t.Fatalf("second retry should not mutate pending delivery: %v, err=%v", retriedAgain, err)
	}

	pending, sending, failed, err := store.DeliveryCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 || sending != 0 || failed != 0 {
		t.Fatalf("queue after manual retry: pending=%d sending=%d failed=%d", pending, sending, failed)
	}
}
