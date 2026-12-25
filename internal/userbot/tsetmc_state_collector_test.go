package userbot

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

type testTSETMCStateSource struct {
	rows     []marketdata.TSETMCInstrumentState
	rawCount int
	err      error
	calls    int
	limits   []int
}

func (s *testTSETMCStateSource) InstrumentStateTop(_ context.Context, top int) ([]marketdata.TSETMCInstrumentState, int, error) {
	s.calls++
	s.limits = append(s.limits, top)
	if s.err != nil {
		return nil, 0, s.err
	}
	return append([]marketdata.TSETMCInstrumentState(nil), s.rows...), s.rawCount, nil
}

func tsetmcStateRow(id, insCode, date, clock, symbol, stateTitle, stateValue, underSupervision string) marketdata.TSETMCInstrumentState {
	return marketdata.TSETMCInstrumentState{
		ID:               marketdata.StringValue(id),
		InsCode:          marketdata.StringValue(insCode),
		Date:             marketdata.StringValue(date),
		Time:             marketdata.StringValue(clock),
		Symbol:           marketdata.StringValue(symbol),
		StateTitle:       marketdata.StringValue(stateTitle),
		StateValue:       marketdata.StringValue(stateValue),
		UnderSupervision: marketdata.StringValue(underSupervision),
	}
}

func TestTSETMCStateCollectorBaselinesThenQueuesOnlyNewSubscribedStateChanges(t *testing.T) {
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

	tehran := time.FixedZone("Asia/Tehran", 3*3600+30*60)
	baselineTime := time.Now().Add(-time.Minute).In(tehran)
	source := &testTSETMCStateSource{
		rawCount: 3,
		rows: []marketdata.TSETMCInstrumentState{
			tsetmcStateRow("0001", "123456789", baselineTime.Format("20060102"), baselineTime.Format("150405"), "فولاد", "مجاز", "مجاز", "0"),
			tsetmcStateRow("0", "123456789", baselineTime.Format("20060102"), baselineTime.Format("150405"), "فولاد", "", "", "0"),
			tsetmcStateRow("1", "123456789", baselineTime.Format("20060102"), baselineTime.Format("150405"), "فولاد", "duplicate ID", "", "0"),
		},
	}
	collector := NewTSETMCStateCollector(store, source, nil)

	first := collector.Poll(ctx)
	if first.RowsSeen != 3 || !first.Baseline || first.RowsNew != 0 ||
		first.MessagesNew != 0 || first.DeliveriesQueued != 0 || first.Errors != 0 {
		t.Fatalf("first valid feed should only establish baseline: %#v", first)
	}
	var cursor []string
	found, err := store.GetGlobalState(ctx, tsetmcStateCursorKey, &cursor)
	if err != nil || !found || len(cursor) != 1 || cursor[0] != "1" {
		t.Fatalf("baseline cursor = %#v found=%v err=%v", cursor, found, err)
	}

	// Empty rolling feed is not a valid new baseline and must not erase ID 1.
	source.rows = nil
	source.rawCount = 0
	empty := collector.Poll(ctx)
	if empty.Baseline || empty.RowsSeen != 0 || empty.Errors != 0 {
		t.Fatalf("empty feed should be ignored without resetting cursor: %#v", empty)
	}
	cursor = nil
	found, err = store.GetGlobalState(ctx, tsetmcStateCursorKey, &cursor)
	if err != nil || !found || len(cursor) != 1 || cursor[0] != "1" {
		t.Fatalf("empty feed changed existing cursor: %#v found=%v err=%v", cursor, found, err)
	}

	event1 := time.Now().Add(2 * time.Minute).In(tehran)
	event2 := time.Now().Add(3 * time.Minute).In(tehran)
	// Simulate a state row that is already in the durable message table, but
	// is not present in the rolling cursor: the UNIQUE table must protect it.
	if _, err := store.db.ExecContext(ctx,
		`INSERT INTO user_bot_messages
		(source,external_id,ins_code,symbol,title,body,published_at,published_epoch,created_at)
		VALUES('tsetmc','state-change:6','123456789','فولاد','existing','','',?,?)`,
		float64(event2.Unix()), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}

	source.rows = []marketdata.TSETMCInstrumentState{
		tsetmcStateRow("1", "123456789", baselineTime.Format("20060102"), baselineTime.Format("150405"), "فولاد", "قدیمی", "", "0"),
		tsetmcStateRow("2", "123456789", event1.Format("20060102"), event1.Format("150405"), "فولاد", "ممنوع-متوقف", "ممنوع", "1"),
		tsetmcStateRow("2", "123456789", event1.Format("20060102"), event1.Format("150405"), "فولاد", "duplicate", "", "0"),
		tsetmcStateRow("3", "999999999", event1.Format("20060102"), event1.Format("150405"), "غیرمشترک", "مجاز", "", "0"),
		tsetmcStateRow("4", "123456789", event1.Format("20060102"), "1234", "فولاد", "زمان نامعتبر", "", "0"),
		tsetmcStateRow("5", "123456789", event2.Format("20060102"), event2.Format("150405"), "فولاد", "", "مجاز", "false"),
		tsetmcStateRow("6", "123456789", event2.Format("20060102"), event2.Format("150405"), "فولاد", "از قبل ذخیره‌شده", "", "0"),
		tsetmcStateRow("00bad", "123456789", event2.Format("20060102"), event2.Format("150405"), "فولاد", "شناسه نامعتبر", "", "0"),
	}
	source.rawCount = len(source.rows)

	second := collector.Poll(ctx)
	if second.RowsNew != 5 || second.MessagesSkippedExisting != 1 ||
		second.MessagesNew != 2 || second.DeliveriesQueued != 2 ||
		second.Baseline || second.Errors != 0 {
		t.Fatalf("unexpected state collection summary: %#v", second)
	}

	rows, err := store.db.QueryContext(ctx,
		`SELECT external_id,symbol,title,body,published_at,published_epoch
		FROM user_bot_messages WHERE source='tsetmc' ORDER BY external_id`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]struct {
		symbol, title, body, publishedAt string
		epoch                            float64
	}{}
	for rows.Next() {
		var id, symbol, title, body, publishedAt string
		var epoch float64
		if err := rows.Scan(&id, &symbol, &title, &body, &publishedAt, &epoch); err != nil {
			t.Fatal(err)
		}
		got[id] = struct {
			symbol, title, body, publishedAt string
			epoch                            float64
		}{symbol, title, body, publishedAt, epoch}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	firstMessage, ok := got["state-change:2"]
	if !ok || firstMessage.symbol != "فولاد" ||
		firstMessage.title != "تغییر وضعیت نماد فولاد" ||
		firstMessage.body != "وضعیت نماد به «ممنوع-متوقف» تغییر کرد.\nاین نماد تحت نظارت است." ||
		firstMessage.publishedAt == "" {
		t.Fatalf("state notification 2 does not match Python text: %#v", firstMessage)
	}
	secondMessage, ok := got["state-change:5"]
	if !ok || secondMessage.body != "وضعیت نماد به «مجاز» تغییر کرد." {
		t.Fatalf("state notification 5 did not use cEtaval fallback: %#v", secondMessage)
	}
	if _, ok := got["state-change:6"]; !ok {
		t.Fatal("previously stored state message disappeared")
	}
	for _, absent := range []string{"state-change:3", "state-change:4", "state-change:00bad"} {
		if _, ok := got[absent]; ok {
			t.Fatalf("unexpected state notification %s was stored", absent)
		}
	}

	var deliveries int
	if err := store.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_bot_deliveries d
		JOIN user_bot_messages m ON m.id=d.message_id
		WHERE m.external_id IN ('state-change:2','state-change:5')`).Scan(&deliveries); err != nil {
		t.Fatal(err)
	}
	if deliveries != 2 {
		t.Fatalf("personal state deliveries = %d, want 2", deliveries)
	}
	var existingDeliveries int
	if err := store.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id WHERE m.external_id='state-change:6'").Scan(&existingDeliveries); err != nil {
		t.Fatal(err)
	}
	if existingDeliveries != 0 {
		t.Fatalf("deduplicated state row generated %d new deliveries", existingDeliveries)
	}

	third := collector.Poll(ctx)
	if third.RowsNew != 0 || third.MessagesNew != 0 || third.DeliveriesQueued != 0 {
		t.Fatalf("repeated feed should not requeue previous state changes: %#v", third)
	}
	if source.calls != 4 {
		t.Fatalf("state feed was polled %d times, want 4", source.calls)
	}
	for _, top := range source.limits {
		if top != tsetmcStateTopLimit {
			t.Fatalf("state feed top limit = %d, want %d", top, tsetmcStateTopLimit)
		}
	}
}

func TestTSETMCStateCollectorDoesNotResetCursorOnFeedErrorOrInvalidRows(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertUser(ctx, User{TelegramUserID: 55, ChatID: 55}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddSymbol(ctx, 55, Symbol{InsCode: "55", Symbol: "نماد"}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Add(time.Minute).In(time.FixedZone("Asia/Tehran", 3*3600+30*60))
	source := &testTSETMCStateSource{rows: []marketdata.TSETMCInstrumentState{
		tsetmcStateRow("10", "55", now.Format("20060102"), now.Format("150405"), "نماد", "baseline", "", "0"),
	}, rawCount: 1}
	collector := NewTSETMCStateCollector(store, source, nil)
	if first := collector.Poll(ctx); !first.Baseline {
		t.Fatalf("initial poll did not establish baseline: %#v", first)
	}

	source.err = context.DeadlineExceeded
	failed := collector.Poll(ctx)
	if failed.Errors != 1 {
		t.Fatalf("source error not reflected in summary: %#v", failed)
	}
	source.err = nil
	source.rows = []marketdata.TSETMCInstrumentState{
		tsetmcStateRow("0", "55", now.Format("20060102"), now.Format("150405"), "نماد", "", "", ""),
	}
	source.rawCount = 1
	invalid := collector.Poll(ctx)
	if invalid.Baseline || invalid.RowsNew != 0 {
		t.Fatalf("invalid-only feed should not replace cursor: %#v", invalid)
	}

	source.rows = []marketdata.TSETMCInstrumentState{
		tsetmcStateRow("10", "55", now.Format("20060102"), now.Format("150405"), "نماد", "baseline", "", "0"),
		tsetmcStateRow("11", "55", now.Format("20060102"), now.Add(time.Second).Format("150405"), "نماد", "تغییر تازه", "", "0"),
	}
	source.rawCount = 2
	recovered := collector.Poll(ctx)
	if recovered.Baseline || recovered.RowsNew != 1 || recovered.MessagesNew != 1 || recovered.DeliveriesQueued != 1 {
		t.Fatalf("collector did not resume from the prior cursor: %#v", recovered)
	}
}

func TestNormalizePositiveDecimalIDUsesStrictDigitsAndRemovesLeadingZeros(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
		ok        bool
	}{
		{"۰۰۰۱۲۳", "123", true},
		{"000", "", false},
		{"", "", false},
		{"1x2", "", false},
		{"١٢٣", "123", true},
	} {
		got, ok := normalizePositiveDecimalID(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("normalizePositiveDecimalID(%q)=(%q,%v), want (%q,%v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}
