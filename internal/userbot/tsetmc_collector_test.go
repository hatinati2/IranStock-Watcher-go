package userbot

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

type testTSETMCMessageSource struct {
	messages []marketdata.UserBotMarketMessage
	err      error
	calls    []string
}

func (s *testTSETMCMessageSource) MessagesByInsCode(_ context.Context, insCode string) ([]marketdata.UserBotMarketMessage, error) {
	s.calls = append(s.calls, insCode)
	if s.err != nil {
		return nil, s.err
	}
	return append([]marketdata.UserBotMarketMessage(nil), s.messages...), nil
}

func tsetmcMessage(id, date, clock, title, body string) marketdata.UserBotMarketMessage {
	return marketdata.UserBotMarketMessage{
		ID: marketdata.StringValue(id), Date: marketdata.StringValue(date),
		Time: marketdata.StringValue(clock), Title: marketdata.StringValue(title),
		Body: marketdata.StringValue(body),
	}
}

func TestTSETMCCollectorBaselinesAndQueuesOnlyPreSubscribedUsers(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.UpsertUser(ctx, User{TelegramUserID: 1001, ChatID: 1001}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 1001, Symbol{InsCode: "123456789", Symbol: "فولاد"}); err != nil {
		t.Fatal(err)
	}
	// A second subscriber joins after the source event. The persisted cutoff
	// must prevent replaying this old-for-the-new-subscriber message.
	future := time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339Nano)
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_users(telegram_user_id,chat_id,created_at,last_seen_at) VALUES(?,?,?,?)",
		1002, 1002, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx,
		"INSERT INTO user_bot_symbols(telegram_user_id,ins_code,symbol,added_at) VALUES(?,?,?,?)",
		1002, "123456789", "فولاد", future); err != nil {
		t.Fatal(err)
	}

	published := time.Now().Add(time.Minute).In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	date := published.Format("20060102")
	clock := published.Format("150405")
	source := &testTSETMCMessageSource{
		messages: []marketdata.UserBotMarketMessage{
			tsetmcMessage("100", date, clock, "baseline", "old source row"),
		},
	}
	collector := NewTSETMCCollector(store, source, nil)

	first := collector.Poll(ctx)
	if first.Symbols != 1 || first.MessagesSeen != 1 || first.NewMessages != 0 || first.DeliveriesQueued != 0 {
		t.Fatalf("first cycle should only establish baseline: %#v", first)
	}
	source.messages = []marketdata.UserBotMarketMessage{
		tsetmcMessage("100", date, clock, "baseline", "old source row"),
		tsetmcMessage("101", date, clock, "توقف نماد فولاد", "توضیح ناظر"),
	}
	second := collector.Poll(ctx)
	if second.NewMessages != 1 || second.DeliveriesQueued != 1 || second.Errors != 0 {
		t.Fatalf("second cycle should queue only the eligible subscriber: %#v", second)
	}

	var messageCount, deliveryCount int
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_messages WHERE source='tsetmc' AND external_id='101'").Scan(&messageCount); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id WHERE m.external_id='101'").Scan(&deliveryCount); err != nil {
		t.Fatal(err)
	}
	if messageCount != 1 || deliveryCount != 1 {
		t.Fatalf("stored messages=%d deliveries=%d, want one each", messageCount, deliveryCount)
	}
	var recipient int64
	if err := store.db.QueryRowContext(ctx,
		"SELECT telegram_user_id FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id WHERE m.external_id='101'").Scan(&recipient); err != nil {
		t.Fatal(err)
	}
	if recipient != 1001 {
		t.Fatalf("delivery recipient = %d, want earlier subscriber 1001", recipient)
	}

	third := collector.Poll(ctx)
	if third.NewMessages != 0 || third.DeliveriesQueued != 0 {
		t.Fatalf("repeat cycle should not enqueue duplicates: %#v", third)
	}
	if len(source.calls) != 3 || source.calls[0] != "123456789" {
		t.Fatalf("unexpected TSETMC source calls: %#v", source.calls)
	}
}

func TestTSETMCCollectorStoresButDoesNotQueueStaleOrUndatedMessages(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertUser(ctx, User{TelegramUserID: 7, ChatID: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 7, Symbol{InsCode: "77", Symbol: "نماد"}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Add(time.Minute).In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	source := &testTSETMCMessageSource{messages: []marketdata.UserBotMarketMessage{
		tsetmcMessage("1", now.Format("20060102"), now.Format("150405"), "baseline", ""),
	}}
	collector := NewTSETMCCollector(store, source, nil)
	if got := collector.Poll(ctx); got.NewMessages != 0 {
		t.Fatalf("baseline unexpectedly inserted messages: %#v", got)
	}
	stale := now.Add(-96 * time.Hour)
	source.messages = []marketdata.UserBotMarketMessage{
		tsetmcMessage("1", now.Format("20060102"), now.Format("150405"), "baseline", ""),
		tsetmcMessage("2", stale.Format("20060102"), stale.Format("150405"), "کهنه", ""),
		tsetmcMessage("3", now.Format("20060102"), "1234", "بدون ساعت معتبر", ""),
	}
	got := collector.Poll(ctx)
	if got.NewMessages != 2 || got.DeliveriesQueued != 0 {
		t.Fatalf("stale/undated rows should be stored without delivery: %#v", got)
	}
	var deliveries, messages int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_bot_deliveries").Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_bot_messages WHERE source='tsetmc'").Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if deliveries != 0 || messages != 2 {
		t.Fatalf("messages=%d deliveries=%d, want 2 and 0", messages, deliveries)
	}
}

func TestTSETMCPublicationParsingUsesTehranEpochAndJalaliDisplay(t *testing.T) {
	message := tsetmcMessage("1", "20261225", "60130", "عنوان", "")
	publication := parseTSETMCMessagePublication(message)
	if publication.epoch == nil {
		t.Fatal("five-digit TSETMC time should produce a publication epoch")
	}
	if publication.display == "" || publication.dateKey != "20261225" {
		t.Fatalf("unexpected parsed publication: %#v", publication)
	}
	if publication.clock != "60130" {
		t.Fatalf("raw clock = %q, want unpadded source clock for sorting", publication.clock)
	}
	withoutEnoughDigits := parseTSETMCMessagePublication(tsetmcMessage("2", "20261225", "1234", "", ""))
	if withoutEnoughDigits.epoch != nil {
		t.Fatalf("short TSETMC clock should not produce an epoch: %#v", withoutEnoughDigits)
	}
	if fmt.Sprint(withoutEnoughDigits.display) == "" {
		t.Fatal("valid date should still be displayed without an epoch")
	}
}

func TestTSETMCCollectorTreatsNullCursorAsMissingButEmptyArrayAsEstablished(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertUser(ctx, User{TelegramUserID: 8, ChatID: 8}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 8, Symbol{InsCode: "88", Symbol: "نماد"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	source := &testTSETMCMessageSource{messages: []marketdata.UserBotMarketMessage{
		tsetmcMessage("1", now.Format("20060102"), now.Format("150405"), "پیام قدیمی", ""),
	}}
	collector := NewTSETMCCollector(store, source, nil)

	if err := store.SetGlobalState(ctx, tsetmcSeenStatePrefix+"88", nil); err != nil {
		t.Fatal(err)
	}
	first := collector.Poll(ctx)
	if first.NewMessages != 0 {
		t.Fatalf("JSON null cursor must baseline, got %#v", first)
	}

	if err := store.SetGlobalState(ctx, tsetmcSeenStatePrefix+"88", []string{}); err != nil {
		t.Fatal(err)
	}
	source.messages = []marketdata.UserBotMarketMessage{
		tsetmcMessage("2", now.Format("20060102"), now.Format("150505"), "پیام جدید", "متن"),
	}
	second := collector.Poll(ctx)
	if second.NewMessages != 1 || second.DeliveriesQueued != 1 {
		t.Fatalf("empty-array cursor should be an established baseline: %#v", second)
	}
}
