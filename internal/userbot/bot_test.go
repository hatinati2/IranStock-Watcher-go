package userbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

type testSymbolSearch struct {
	items []marketdata.Instrument
}

func (s testSymbolSearch) SearchUserBotInstruments(_ context.Context, query string) ([]marketdata.Instrument, error) {
	if query != "فولاد" {
		return nil, fmt.Errorf("unexpected query %q", query)
	}
	return s.items, nil
}

func TestBotMembershipGateAndPersonalSymbolFlow(t *testing.T) {
	var sentMessages []string
	var membershipCalls int
	var nextMessageID int64 = 100
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			membershipCalls++
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"member","is_member":true}}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var payload struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			sentMessages = append(sentMessages, payload.Text)
			nextMessageID++
			_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, nextMessageID)
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			var payload struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			sentMessages = append(sentMessages, payload.Text)
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":102}}`)
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":102}}`)
		default:
			t.Fatalf("unexpected Telegram request: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	store, err := OpenStore(context.Background(), t.TempDir()+"/users.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	bot := NewBot(Config{
		Token: testUserBotToken, RequiredChannel: "@market_channel",
		JoinURL: "https://t.me/market_channel",
	}, store, NewAPI(testUserBotToken, server.Client(), server.URL), testSymbolSearch{
		items: []marketdata.Instrument{{
			InsCode: "123456789", Symbol: "فولاد", Name: "فولاد مبارکه", FlowTitle: "بورس",
		}},
	}, nil)

	callback := CallbackQuery{
		ID: "callback-1", From: UserIdentity{ID: 1001, Username: "buyer"},
		Message: MessageUpdate{ID: 20, Chat: Chat{ID: 1001, Type: "private"}},
		Data:    "membership:check",
	}
	if err := bot.ProcessUpdate(context.Background(), Update{ID: 1, CallbackQuery: &callback}); err != nil {
		t.Fatal(err)
	}
	if len(sentMessages) != 1 || !strings.Contains(sentMessages[0], "عضویت شما تأیید شده است") {
		t.Fatalf("main menu not sent after membership verification: %#v", sentMessages)
	}
	if !bot.hasAccess(context.Background(), 1001) {
		t.Fatal("verified membership was not cached")
	}
	cachedCheck := callback
	cachedCheck.ID = "callback-cache"
	if err := bot.ProcessUpdate(context.Background(), Update{ID: 2, CallbackQuery: &cachedCheck}); err != nil {
		t.Fatal(err)
	}
	if membershipCalls != 1 {
		t.Fatalf("cached membership triggered %d Telegram checks, want one", membershipCalls)
	}

	searchCommand := MessageUpdate{
		Chat: Chat{ID: 1001, Type: "private"},
		From: UserIdentity{ID: 1001}, Text: "/search",
	}
	if err := bot.ProcessUpdate(context.Background(), Update{ID: 3, Message: &searchCommand}); err != nil {
		t.Fatal(err)
	}
	searchText := MessageUpdate{
		Chat: Chat{ID: 1001, Type: "private"},
		From: UserIdentity{ID: 1001}, Text: "فولاد",
	}
	if err := bot.ProcessUpdate(context.Background(), Update{ID: 4, Message: &searchText}); err != nil {
		t.Fatal(err)
	}

	state, found, err := store.UserState(context.Background(), 1001, "symbol_flow_message_id")
	if err != nil || !found || state == "" {
		t.Fatalf("symbol flow state = %q, found=%v, err=%v", state, found, err)
	}
	candidate, found, err := store.SymbolCandidate(context.Background(), 1001, "123456789", 1)
	if err != nil || !found || candidate.Symbol != "فولاد" {
		t.Fatalf("cached candidate = %#v, found=%v, err=%v", candidate, found, err)
	}

	addCallback := CallbackQuery{
		ID: "callback-2", From: UserIdentity{ID: 1001},
		Message: MessageUpdate{ID: 104, Chat: Chat{ID: 1001, Type: "private"}},
		Data:    "symbol:add:123456789",
	}
	if err := bot.ProcessUpdate(context.Background(), Update{ID: 5, CallbackQuery: &addCallback}); err != nil {
		t.Fatal(err)
	}
	symbols, err := store.UserSymbols(context.Background(), 1001)
	if err != nil || len(symbols) != 1 || symbols[0].Symbol != "فولاد" {
		t.Fatalf("personal watchlist = %#v, err=%v", symbols, err)
	}
	if len(sentMessages) < 3 {
		t.Fatalf("expected menu and symbol-flow messages; got %d", len(sentMessages))
	}
}
