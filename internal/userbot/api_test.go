package userbot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testTokenForAPI = "123456:abcdefGHIJKLMNOPQRSTUVWXYZ_123456"

func TestAPIGetMeMembershipAndLongPolling(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+testTokenForAPI+"/getMe" &&
			r.URL.Path != "/bot"+testTokenForAPI+"/getChatMember" &&
			r.URL.Path != "/bot"+testTokenForAPI+"/getUpdates" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"id":987,"is_bot":true,"username":"users_bot"}}`)
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["chat_id"] != "@market_channel" || payload["user_id"] != float64(1001) {
				t.Fatalf("unexpected membership payload: %#v", payload)
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"member","user":{"id":1001}}}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload["timeout"] != float64(longPollTimeout) {
				t.Fatalf("poll timeout = %#v", payload["timeout"])
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"result":[{"update_id":7,"message":{"message_id":1,"chat":{"id":1001,"type":"private"},"from":{"id":1001},"text":"/start"}}]}`)
		}
	}))
	defer server.Close()

	api := NewAPI(testTokenForAPI, server.Client(), server.URL)
	info, err := api.GetMe(context.Background())
	if err != nil || info.ID != 987 || info.Username != "users_bot" {
		t.Fatalf("getMe = %#v, err=%v", info, err)
	}
	member, err := api.GetChatMember(context.Background(), "@market_channel", 1001)
	if err != nil || member.Status != "member" {
		t.Fatalf("getChatMember = %#v, err=%v", member, err)
	}
	updates, err := api.GetUpdates(context.Background(), 6)
	if err != nil || len(updates) != 1 || updates[0].ID != 7 || updates[0].Message.Text != "/start" {
		t.Fatalf("getUpdates = %#v, err=%v", updates, err)
	}
}

func TestAPIErrorsNeverExposeBotToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":403,"description":"Forbidden https://api.telegram.org/bot%s/getMe"}`, testTokenForAPI)
	}))
	defer server.Close()
	_, err := NewAPI(testTokenForAPI, server.Client(), server.URL).GetMe(context.Background())
	if err == nil || strings.Contains(err.Error(), testTokenForAPI) {
		t.Fatalf("token leaked in Telegram error: %v", err)
	}
}


type userBotDeadlineRoundTripper struct {
	t *testing.T
}

func (rt userBotDeadlineRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	rt.t.Helper()
	deadline, ok := request.Context().Deadline()
	if !ok {
		rt.t.Fatal("Telegram request has no context deadline")
	}
	remaining := time.Until(deadline)
	var body string
	switch {
	case strings.HasSuffix(request.URL.Path, "/getMe"):
		if remaining < 4*time.Second || remaining > 7*time.Second {
			rt.t.Fatalf("interactive timeout remaining = %s, want about 6s", remaining)
		}
		body = `{"ok":true,"result":{"id":987,"is_bot":true}}`
	case strings.HasSuffix(request.URL.Path, "/getUpdates"):
		if remaining < 40*time.Second || remaining > 46*time.Second {
			rt.t.Fatalf("long-poll timeout remaining = %s, want about 45s", remaining)
		}
		body = `{"ok":true,"result":[]}`
	default:
		rt.t.Fatalf("unexpected Telegram request: %s", request.URL.Path)
	}
	return &http.Response{
		Status: "200 OK", StatusCode: http.StatusOK,
		Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)),
		Request: request,
	}, nil
}

func TestAPIMethodsUseSeparateInteractiveAndLongPollTimeouts(t *testing.T) {
	client := &http.Client{Transport: userBotDeadlineRoundTripper{t: t}}
	api := NewAPI(testTokenForAPI, client, "https://api.telegram.test")
	if _, err := api.GetMe(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := api.GetUpdates(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
}
