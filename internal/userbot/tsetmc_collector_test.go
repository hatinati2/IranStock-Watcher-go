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
	if first.Symbols != 1 || first.MessagesSeen != 1 || first.NewMessages != 1 || first.DeliveriesQueued != 1 {
		t.Fatalf("first scan should deliver a recent notice while establishing the cursor: %#v", first)
	}
	var baselineRecipient int64
	if err := store.db.QueryRowContext(ctx,
		"SELECT telegram_user_id FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id WHERE m.source='tsetmc' AND m.external_id='100'",
	).Scan(&baselineRecipient); err != nil {
		t.Fatal(err)
	}
	if baselineRecipient != 1001 {
		t.Fatalf("initial recent notice recipient = %d, want the pre-subscribed user 1001", baselineRecipient)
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

	now := time.Now().In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	stale := now.Add(-96 * time.Hour)
	source := &testTSETMCMessageSource{messages: []marketdata.UserBotMarketMessage{
		tsetmcMessage("1", stale.Format("20060102"), stale.Format("150405"), "baseline", ""),
	}}
	collector := NewTSETMCCollector(store, source, nil)
	if got := collector.Poll(ctx); got.NewMessages != 0 {
		t.Fatalf("old history should only establish the baseline: %#v", got)
	}
	source.messages = []marketdata.UserBotMarketMessage{
		tsetmcMessage("1", stale.Format("20060102"), stale.Format("150405"), "baseline", ""),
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

func TestTSETMCCollectorRecoversRecentNoticeAlreadyInCursorButNotStored(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const userID int64 = 18101
	const insCode = "ins-tse-recover"
	if err := store.UpsertUser(ctx, User{TelegramUserID: userID, ChatID: userID}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, userID, Symbol{InsCode: insCode, Symbol: "خودرو"}); err != nil {
		t.Fatal(err)
	}

	firstTime := time.Now().Add(90 * time.Second).In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	missedTime := firstTime.Add(10 * time.Second)
	firstNotice := tsetmcMessage(
		"tse-first-stored", firstTime.Format("20060102"), firstTime.Format("150405"),
		"پیام ثبت‌شده", "متن اول",
	)
	missedNotice := tsetmcMessage(
		"tse-seen-but-not-stored", missedTime.Format("20060102"), missedTime.Format("150405"),
		"پیام جاافتاده", "متن دوم",
	)
	source := &testTSETMCMessageSource{messages: []marketdata.UserBotMarketMessage{firstNotice}}
	collector := NewTSETMCCollector(store, source, nil)

	baseline := collector.Poll(ctx)
	if baseline.NewMessages != 1 || baseline.DeliveriesQueued != 1 {
		t.Fatalf("initial recent notice should be stored and queued: %#v", baseline)
	}

	// Reproduce a previous run that advanced its cursor before persisting this
	// recent message. The cursor is not a delivery ledger; the next poll must
	// recover it from the source because no durable message row exists yet.
	source.messages = []marketdata.UserBotMarketMessage{firstNotice, missedNotice}
	if err := store.SetGlobalState(ctx, tsetmcSeenStatePrefix+insCode,
		[]string{"tse-first-stored", "tse-seen-but-not-stored"}); err != nil {
		t.Fatal(err)
	}
	recovered := collector.Poll(ctx)
	if recovered.NewMessages != 1 || recovered.DeliveriesQueued != 1 || recovered.Errors != 0 {
		t.Fatalf("recent notice absent from the message table was not recovered: %#v", recovered)
	}

	var messages, deliveries int
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_messages WHERE source='tsetmc' AND ins_code=?",
		insCode,
	).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id WHERE m.source='tsetmc' AND m.ins_code=?",
		insCode,
	).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if messages != 2 || deliveries != 2 {
		t.Fatalf("recovery rows: messages=%d deliveries=%d; want two each", messages, deliveries)
	}
}

func TestEnqueueMarketMessageDeduplicatesReissuedTSETMCNoticeByNormalizedContent(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const userID int64 = 18102
	const insCode = "ins-duplicate"
	if err := store.UpsertUser(ctx, User{TelegramUserID: userID, ChatID: userID}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, userID, Symbol{InsCode: insCode, Symbol: "خودرو"}); err != nil {
		t.Fatal(err)
	}

	eventEpoch := float64(time.Now().Add(time.Minute).UnixNano()) / float64(time.Second)
	first := MarketMessage{
		Source: "tsetmc", ExternalID: "tsetmc-original-id", InsCode: insCode, Symbol: "خودرو",
		Title:       "آغاز دوره معاملاتي اختيار خودرو",
		Body:        "متن اطلاعیه شامل جزئيات قراردادها",
		PublishedAt: "۱۴۰۵/۱۰/۰۵ ۰۹:۵۴:۰۳", PublishedEpoch: &eventEpoch,
	}
	inserted, queued, err := store.EnqueueMarketMessage(ctx, first)
	if err != nil || !inserted || queued != 1 {
		t.Fatalf("first notice: inserted=%v queued=%d err=%v", inserted, queued, err)
	}

	reissuedEpoch := eventEpoch + 1
	reissued := MarketMessage{
		Source: "tsetmc", ExternalID: "tsetmc-reissued-id", InsCode: insCode, Symbol: "خودرو",
		Title:       "آغاز دوره معاملاتی اختیار خودرو",
		Body:        "متن اطلاعیه شامل   جزئیات قراردادها‌",
		PublishedAt: "۱۴۰۵/۱۰/۰۵ ۰۹:۵۴:۰۴", PublishedEpoch: &reissuedEpoch,
	}
	duplicateInserted, duplicateQueued, err := store.EnqueueMarketMessage(ctx, reissued)
	if err != nil || duplicateInserted || duplicateQueued != 0 {
		t.Fatalf("reissued same notice should be deduplicated: inserted=%v queued=%d err=%v",
			duplicateInserted, duplicateQueued, err)
	}

	changedEpoch := eventEpoch + 1
	changed := reissued
	changed.ExternalID = "tsetmc-updated-content-id"
	changed.Body = "متن اصلاح‌شده اطلاعیه شامل جزئیات قراردادها"
	changed.PublishedEpoch = &changedEpoch
	changedInserted, changedQueued, err := store.EnqueueMarketMessage(ctx, changed)
	if err != nil || !changedInserted || changedQueued != 1 {
		t.Fatalf("real content change should remain deliverable: inserted=%v queued=%d err=%v",
			changedInserted, changedQueued, err)
	}

	var messages, deliveries int
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_messages WHERE source='tsetmc' AND ins_code=?",
		insCode,
	).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id WHERE m.source='tsetmc' AND m.ins_code=?",
		insCode,
	).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if messages != 2 || deliveries != 2 {
		t.Fatalf("content dedup rows: messages=%d deliveries=%d; want two each", messages, deliveries)
	}
}

func TestNormalizeTSETMCContentMatchesPythonCompatibilityAndPersianNormalization(t *testing.T) {
	left := normalizeTSETMCContent("Ａ متن  معاملاتي‌   خودرو‍")
	right := normalizeTSETMCContent("A متن معاملاتی خودرو")
	if left != right {
		t.Fatalf("normalization mismatch: %q != %q", left, right)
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
	now := time.Now().Add(time.Minute).In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	source := &testTSETMCMessageSource{messages: []marketdata.UserBotMarketMessage{
		tsetmcMessage("1", now.Format("20060102"), now.Format("150405"), "پیام قدیمی", ""),
	}}
	collector := NewTSETMCCollector(store, source, nil)

	if err := store.SetGlobalState(ctx, tsetmcSeenStatePrefix+"88", nil); err != nil {
		t.Fatal(err)
	}
	first := collector.Poll(ctx)
	if first.NewMessages != 1 || first.DeliveriesQueued != 1 {
		t.Fatalf("JSON null cursor must establish a baseline and still deliver recent notices: %#v", first)
	}

	if err := store.SetGlobalState(ctx, tsetmcSeenStatePrefix+"88", []string{}); err != nil {
		t.Fatal(err)
	}
	source.messages = []marketdata.UserBotMarketMessage{
		tsetmcMessage("2", now.Format("20060102"), now.Format("150405"), "پیام جدید", "متن"),
	}
	second := collector.Poll(ctx)
	if second.NewMessages != 1 || second.DeliveriesQueued != 1 {
		t.Fatalf("empty-array cursor should be an established baseline: %#v", second)
	}
}
