package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenCreatesManagerSchemaAndDefaults(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "data", "iranstock.db")

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer store.Close()

	settings, err := store.Settings(ctx)
	if err != nil {
		t.Fatalf("Settings returned error: %v", err)
	}
	if settings["poll_interval"] != "45" {
		t.Fatalf("poll_interval = %q, want 45", settings["poll_interval"])
	}
	if settings["codal_enabled"] != "1" {
		t.Fatalf("codal_enabled = %q, want 1", settings["codal_enabled"])
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file was not created: %v", err)
	}
}

func TestSettingsStateAndWatchlistSurviveReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "iranstock.db")

	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"poll_interval":    "90",
		"telegram_chat_id": "123456",
		"unknown_key":      "must-not-be-persisted",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetState(ctx, "monitor_enabled", true); err != nil {
		t.Fatal(err)
	}
	added, err := store.AddWatchItem(ctx, WatchItem{
		InstrumentCode: "123456789",
		Symbol:         "فولاد",
		Name:           "فولاد مبارکه",
		Flow:           "1",
	})
	if err != nil || !added {
		t.Fatalf("AddWatchItem = (%v, %v), want (true, nil)", added, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	settings, err := reopened.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings["poll_interval"] != "90" || settings["telegram_chat_id"] != "123456" {
		t.Fatalf("persisted settings were not retained: %#v", settings)
	}
	if _, exists := settings["unknown_key"]; exists {
		t.Fatal("unknown settings key was unexpectedly persisted")
	}
	var enabled bool
	found, err := reopened.GetState(ctx, "monitor_enabled", &enabled)
	if err != nil || !found || !enabled {
		t.Fatalf("GetState = (%v, %v, %v), want (true, nil, true)", found, err, enabled)
	}
	items, err := reopened.Watchlist(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Symbol != "فولاد" {
		t.Fatalf("Watchlist = %#v, want the persisted فولاد item", items)
	}
}

func TestMessageEnqueueIsIdempotentAndTracksDeliveries(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "iranstock.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	message := Message{
		Source:      "tsetmc",
		ExternalID:  "notice-1",
		Symbol:      "فملی",
		Title:       "پیام ناظر",
		Body:        "متن اطلاعیه",
		PublishedAt: "1405/09/20",
	}
	id, inserted, err := store.EnqueueMessage(ctx, message, []string{"12345", "@observer"})
	if err != nil || !inserted || id == 0 {
		t.Fatalf("first EnqueueMessage = (%d, %v, %v)", id, inserted, err)
	}
	sameID, inserted, err := store.EnqueueMessage(ctx, message, []string{"12345", "@observer"})
	if err != nil || inserted || sameID != id {
		t.Fatalf("duplicate EnqueueMessage = (%d, %v, %v), want same ID and inserted=false", sameID, inserted, err)
	}
	pending, err := store.PendingDeliveryCount(ctx)
	if err != nil || pending != 2 {
		t.Fatalf("PendingDeliveryCount = (%d, %v), want (2, nil)", pending, err)
	}
	messages, err := store.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].DeliveryCount != 2 || messages[0].PendingCount != 2 {
		t.Fatalf("Messages = %#v, want one message and two pending deliveries", messages)
	}
}

func TestOpenRejectsSymlinkDatabasePath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.db")
	if err := os.WriteFile(target, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "linked.db")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if _, err := Open(context.Background(), link); err == nil {
		t.Fatal("Open accepted a symlink database path")
	}
}
