package userbot

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSeparateStorePersistsMembershipSymbolsAndFlowState(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode = %o, want 600", info.Mode().Perm())
	}
	if err := store.UpsertUser(ctx, User{
		TelegramUserID: 1001, ChatID: 1001, Username: "market_user", FirstName: "User",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, 1001, "@market_channel", "member", true,
		float64(time.Now().Add(time.Minute).Unix()), 0); err != nil {
		t.Fatal(err)
	}
	ok, err := store.HasValidMembership(ctx, 1001, "@market_channel", float64(time.Now().Unix()))
	if err != nil || !ok {
		t.Fatalf("membership cache = %v, err=%v", ok, err)
	}
	if err := store.SetUserState(ctx, 1001, "pending_action", "search_symbol"); err != nil {
		t.Fatal(err)
	}
	state, found, err := store.UserState(ctx, 1001, "pending_action")
	if err != nil || !found || state != "search_symbol" {
		t.Fatalf("user state = %q, found=%v, err=%v", state, found, err)
	}
	added, err := store.AddSymbol(ctx, 1001, Symbol{
		InsCode: "123456789", Symbol: "فولاد", Name: "فولاد مبارکه", Flow: "بورس",
	})
	if err != nil || !added {
		t.Fatalf("add symbol = %v, err=%v", added, err)
	}
	symbols, err := store.UserSymbols(ctx, 1001)
	if err != nil || len(symbols) != 1 || symbols[0].Symbol != "فولاد" {
		t.Fatalf("user symbols = %#v, err=%v", symbols, err)
	}
	if _, err := store.RemoveSymbol(ctx, 1001, "123456789"); err != nil {
		t.Fatal(err)
	}
	symbols, err = store.UserSymbols(ctx, 1001)
	if err != nil || len(symbols) != 0 {
		t.Fatalf("symbols after removal = %#v, err=%v", symbols, err)
	}
}

func TestStoreRejectsDatabaseSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.sqlite3")
	if err := os.WriteFile(target, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "linked.sqlite3")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if _, err := OpenStore(context.Background(), link); err == nil {
		t.Fatal("symbolic-link database was accepted")
	}
}

func TestMembershipCacheExpiresAndIsChannelSpecific(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().Unix()
	if err := store.UpsertUser(ctx, User{TelegramUserID: 9, ChatID: 9}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMembership(ctx, 9, "@channel_a", "member", true, float64(now+30), 0); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		channel string
		now     float64
		want    bool
	}{
		{"@channel_a", float64(now), true},
		{"@channel_a", float64(now + 31), false},
		{"@channel_b", float64(now), false},
	} {
		got, err := store.HasValidMembership(ctx, 9, tc.channel, tc.now)
		if err != nil || got != tc.want {
			t.Fatalf("channel %s at %.0f: got %v, err=%v, want %v", tc.channel, tc.now, got, err, tc.want)
		}
	}
}

func TestMembershipUpdatesAccessStateAndBlankProfileDoesNotEraseNames(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.UpsertUser(ctx, User{TelegramUserID: 55, ChatID: 55, Username: "saved_name", FirstName: "نام"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUser(ctx, User{TelegramUserID: 55, ChatID: 55}); err != nil {
		t.Fatal(err)
	}
	var username, firstName string
	if err := store.db.QueryRowContext(ctx,
		"SELECT username,first_name FROM user_bot_users WHERE telegram_user_id=?", 55,
	).Scan(&username, &firstName); err != nil {
		t.Fatal(err)
	}
	if username != "saved_name" || firstName != "نام" {
		t.Fatalf("blank profile update erased existing values: username=%q first=%q", username, firstName)
	}
	if err := store.RecordMembership(ctx, 55, "@market_channel", "member", true,
		float64(time.Now().Add(time.Minute).Unix()), 0); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := store.db.QueryRowContext(ctx,
		"SELECT access_state FROM user_bot_users WHERE telegram_user_id=?", 55,
	).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "active" {
		t.Fatalf("membership active state = %q, want active", state)
	}
	if err := store.RecordMembership(ctx, 55, "@market_channel", "left", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx,
		"SELECT access_state FROM user_bot_users WHERE telegram_user_id=?", 55,
	).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "pending" {
		t.Fatalf("membership pending state = %q, want pending", state)
	}
}

func TestCandidateCacheKeepsOtherUnexpiredSearchResults(t *testing.T) {
	ctx := context.Background()
	store, err := OpenStore(ctx, filepath.Join(t.TempDir(), "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.UpsertUser(ctx, User{TelegramUserID: 88, ChatID: 88}); err != nil {
		t.Fatal(err)
	}
	expiry := float64(time.Now().Add(time.Minute).Unix())
	if err := store.CacheSymbolCandidates(ctx, 88, []SymbolCandidate{
		{InsCode: "1", Symbol: "فولاد", ExpiresAt: expiry},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CacheSymbolCandidates(ctx, 88, []SymbolCandidate{
		{InsCode: "2", Symbol: "وبملت", ExpiresAt: expiry},
	}); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"1", "2"} {
		if _, ok, err := store.SymbolCandidate(ctx, 88, code, float64(time.Now().Unix())); err != nil || !ok {
			t.Fatalf("candidate %s was lost, ok=%v err=%v", code, ok, err)
		}
	}
}

