package httpapi

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

func TestUserBotBackupDownloadAndRestoreRequireAdminAndCSRF(t *testing.T) {
	server := newTestServer(t, "/panel")
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.sqlite3")
	sourceStore, err := userbot.OpenStore(context.Background(), sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := sourceStore.UpsertUser(context.Background(), userbot.User{
		TelegramUserID: 40404, ChatID: 40404, Username: "restored-user", FirstName: "Restored User",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sourceStore.AddSymbol(context.Background(), 40404, userbot.Symbol{
		InsCode: "restore-code", Symbol: "فولاد", Name: "فولاد مبارکه", Flow: "بورس",
	}); err != nil {
		t.Fatal(err)
	}
	if err := sourceStore.Close(); err != nil {
		t.Fatal(err)
	}
	sourceManager := userbot.NewManager(server.store, filepath.Join(dir, "source.env"), sourcePath, marketdata.NewTSETMCClient(nil, ""))
	payload, err := sourceManager.ExportMembersBackup(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	targetPath := filepath.Join(dir, "target.sqlite3")
	targetStore, err := userbot.OpenStore(context.Background(), targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := targetStore.UpsertUser(context.Background(), userbot.User{
		TelegramUserID: 30303, ChatID: 30303, Username: "keep-me", FirstName: "Existing",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := targetStore.AddSymbol(context.Background(), 30303, userbot.Symbol{
		InsCode: "keep", Symbol: "شستا", Name: "شستا",
	}); err != nil {
		t.Fatal(err)
	}
	if err := targetStore.Close(); err != nil {
		t.Fatal(err)
	}
	manager := userbot.NewManager(server.store, filepath.Join(dir, "target.env"), targetPath, marketdata.NewTSETMCClient(nil, ""))
	server.SetUserBotManager(manager)

	anonymous := httptest.NewRecorder()
	server.Handler().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/panel/user-bot/backup", nil))
	if anonymous.Code != http.StatusSeeOther || anonymous.Header().Get("Location") != "/panel/login" {
		t.Fatalf("anonymous backup GET = %d %q", anonymous.Code, anonymous.Header().Get("Location"))
	}

	cookie, csrf := loginTestAdmin(t, server)
	download := httptest.NewRequest(http.MethodGet, "/panel/user-bot/backup", nil)
	download.AddCookie(cookie)
	downloadResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(downloadResponse, download)
	if downloadResponse.Code != http.StatusOK ||
		!strings.Contains(downloadResponse.Header().Get("Content-Disposition"), "iranstock-userbot-members-") ||
		downloadResponse.Header().Get("Cache-Control") != "no-store, private" ||
		!strings.Contains(downloadResponse.Body.String(), "iranstock-user-bot-members") {
		t.Fatalf("backup download failed: status=%d headers=%v body=%s", downloadResponse.Code, downloadResponse.Header(), downloadResponse.Body.String())
	}

	noCSRFBody, noCSRFMime := userBotBackupMultipart(t, "", "members.json", payload)
	noCSRF := httptest.NewRequest(http.MethodPost, "/panel/user-bot/restore", noCSRFBody)
	noCSRF.Header.Set("Content-Type", noCSRFMime)
	noCSRF.AddCookie(cookie)
	noCSRFResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(noCSRFResponse, noCSRF)
	if noCSRFResponse.Code != http.StatusBadRequest {
		t.Fatalf("restore POST without CSRF status=%d body=%s", noCSRFResponse.Code, noCSRFResponse.Body.String())
	}

	body, contentType := userBotBackupMultipart(t, csrf, "members.json", payload)
	restore := httptest.NewRequest(http.MethodPost, "/panel/user-bot/restore", body)
	restore.Header.Set("Content-Type", contentType)
	restore.AddCookie(cookie)
	restoreResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(restoreResponse, restore)
	if restoreResponse.Code != http.StatusSeeOther ||
		restoreResponse.Header().Get("Location") != "/panel/user-bot/settings?result=restored&users=1&symbols=1" {
		t.Fatalf("restore POST status=%d location=%q body=%s", restoreResponse.Code, restoreResponse.Header().Get("Location"), restoreResponse.Body.String())
	}

	restored, err := userbot.OpenStore(context.Background(), targetPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	importedSymbols, err := restored.UserSymbols(context.Background(), 40404)
	if err != nil || len(importedSymbols) != 1 || importedSymbols[0].Symbol != "فولاد" {
		t.Fatalf("restored user symbols = %#v err=%v", importedSymbols, err)
	}
	keptSymbols, err := restored.UserSymbols(context.Background(), 30303)
	if err != nil || len(keptSymbols) != 1 || keptSymbols[0].Symbol != "شستا" {
		t.Fatalf("pre-existing user symbols were not preserved: %#v err=%v", keptSymbols, err)
	}

	badBody, badType := userBotBackupMultipart(t, csrf, "members.txt", payload)
	bad := httptest.NewRequest(http.MethodPost, "/panel/user-bot/restore", badBody)
	bad.Header.Set("Content-Type", badType)
	bad.AddCookie(cookie)
	badResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(badResponse, bad)
	if badResponse.Code != http.StatusBadRequest || !strings.Contains(badResponse.Body.String(), "فقط فایل پشتیبان با پسوند JSON") {
		t.Fatalf("non-JSON upload was not rejected: status=%d body=%s", badResponse.Code, badResponse.Body.String())
	}
}

func userBotBackupMultipart(t *testing.T, csrf, filename string, payload []byte) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if csrf != "" {
		if err := writer.WriteField("csrf", csrf); err != nil {
			t.Fatal(err)
		}
	}
	file, err := writer.CreateFormFile("backup_file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, writer.FormDataContentType()
}

func TestUserBotRestoreUploadLimitAndMissingFile(t *testing.T) {
	server := newTestServer(t, "/panel")
	dir := t.TempDir()
	manager := userbot.NewManager(server.store, filepath.Join(dir, "user-bot.env"), filepath.Join(dir, "user-bot.sqlite3"), nil)
	server.SetUserBotManager(manager)
	cookie, csrf := loginTestAdmin(t, server)

	missingBody, missingType := userBotBackupMultipart(t, csrf, "", nil)
	missing := httptest.NewRequest(http.MethodPost, "/panel/user-bot/restore", missingBody)
	missing.Header.Set("Content-Type", missingType)
	missing.AddCookie(cookie)
	missingResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(missingResponse, missing)
	if missingResponse.Code != http.StatusBadRequest {
		t.Fatalf("missing file response status=%d body=%s", missingResponse.Code, missingResponse.Body.String())
	}

	oversized := bytes.Repeat([]byte("x"), userbot.MaxUserBotBackupBytes+100)
	body, contentType := userBotBackupMultipart(t, csrf, "oversized.json", oversized)
	request := httptest.NewRequest(http.MethodPost, "/panel/user-bot/restore", body)
	request.Header.Set("Content-Type", contentType)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("oversized file response status=%d", response.Code)
	}
	if _, err := os.Stat(filepath.Join(dir, "user-bot.sqlite3")); err == nil {
		t.Fatal("invalid upload unexpectedly created the user-bot database")
	}
}
