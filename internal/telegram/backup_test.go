package telegram

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const backupTelegramTestToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

func TestGetChatMemberUsesBotAPIAndReturnsPostingPermission(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/bot"+backupTelegramTestToken+"/getChatMember" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("chat_id") != "@backup_channel" || r.URL.Query().Get("user_id") != "123456789" {
			t.Errorf("unexpected query: %v", r.URL.Query())
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"status":"administrator","can_post_messages":true}}`)
	}))
	defer upstream.Close()

	member, err := NewClient(upstream.Client(), upstream.URL).GetChatMember(context.Background(), backupTelegramTestToken, "@backup_channel", 123456789)
	if err != nil {
		t.Fatal(err)
	}
	if member.Status != "administrator" || member.CanPostMessages == nil || !*member.CanPostMessages {
		t.Fatalf("unexpected membership: %#v", member)
	}
}

func TestSendDocumentUsesMultipartBotAPI(t *testing.T) {
	var gotChat, gotCaption, gotFilename, gotContent string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+backupTelegramTestToken+"/sendDocument" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data; boundary=") {
			t.Errorf("content type is not multipart: %q", r.Header.Get("Content-Type"))
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Errorf("multipart reader: %v", err)
			http.Error(w, "invalid multipart", http.StatusBadRequest)
			return
		}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("next part: %v", err)
				break
			}
			switch part.FormName() {
			case "chat_id":
				value, _ := io.ReadAll(part)
				gotChat = string(value)
			case "caption":
				value, _ := io.ReadAll(part)
				gotCaption = string(value)
			case "document":
				gotFilename = part.FileName()
				value, _ := io.ReadAll(part)
				gotContent = string(value)
			}
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":998}}`)
	}))
	defer upstream.Close()

	messageID, err := NewClient(upstream.Client(), upstream.URL).SendDocument(
		context.Background(), backupTelegramTestToken, "@backup_channel", "full-backup.zip", []byte("PK\x03\x04contents"), "backup caption",
	)
	if err != nil {
		t.Fatal(err)
	}
	if messageID != 998 || gotChat != "@backup_channel" || gotCaption != "backup caption" ||
		gotFilename != "full-backup.zip" || gotContent != "PK\x03\x04contents" {
		t.Fatalf("message=%d chat=%q caption=%q filename=%q content=%q", messageID, gotChat, gotCaption, gotFilename, gotContent)
	}
}

func TestSendDocumentRejectsOversizeAndUnsafeFilename(t *testing.T) {
	client := NewClient(nil, "")
	if _, err := client.SendDocument(context.Background(), backupTelegramTestToken, "@backup_channel", "bad/name.zip", []byte("x"), ""); err == nil {
		t.Fatal("unsafe filename was accepted")
	}
	tooLarge := make([]byte, MaxDocumentBytes+1)
	if _, err := client.SendDocument(context.Background(), backupTelegramTestToken, "@backup_channel", "backup.zip", tooLarge, ""); err == nil {
		t.Fatal("oversized document was accepted")
	}
}
