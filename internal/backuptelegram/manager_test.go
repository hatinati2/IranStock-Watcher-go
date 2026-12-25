package backuptelegram

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	managementalerts "github.com/hatinati2/IranStock-Watcher-go/internal/alerts"
	"github.com/hatinati2/IranStock-Watcher-go/internal/compatbackup"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
)

const testBackupBotToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

func newBackupTestManager(t *testing.T, client *telegram.Client) (*Manager, *storage.Store, compatbackup.Config) {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.Open(context.Background(), filepath.Join(dir, "manager.sqlite3"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	config := compatbackup.ConfigFromEnvironment(store.DatabasePath())
	config.CurrentEnv["PANEL_PATH"] = "iranstock"
	config.CurrentEnv["ADMIN_USER"] = "admin"
	config.CurrentEnv["ADMIN_PASSWORD_HASH"] = "pbkdf2:sha256:1000$c2FsdC1mb3ItdGVzdA$ea2a46a40bae1934b62177e39d7ed83612f46b20d01b0e4c4552fc0fee95455e"
	config.CurrentEnv["SESSION_SECRET"] = "0123456789abcdef0123456789abcdef"
	return NewManager(store, config, client, nil), store, config
}

func TestSaveNormalizesPrivatePostLinkAndKeepsTokenOutsideSummary(t *testing.T) {
	manager, _, config := newBackupTestManager(t, nil)
	values := url.Values{
		"bot_token":        {testBackupBotToken},
		"channel_id":       {"https://t.me/c/1234567890/8080"},
		"interval_minutes": {"15"},
		"enabled":          {"on"},
	}
	if err := manager.Save(values); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(config.DataDir, configFilename))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config permissions = %o, want 600", info.Mode().Perm())
	}
	summary, err := manager.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !summary.TokenSaved || summary.ChannelID != "-1001234567890" || summary.IntervalMinutes != 15 || !summary.Enabled {
		t.Fatalf("unexpected summary: %#v", summary)
	}
	if summary.NextRun == "" || strings.Contains(fmt.Sprint(summary), testBackupBotToken) {
		t.Fatalf("schedule missing or token leaked: %#v", summary)
	}
	raw, err := os.ReadFile(filepath.Join(config.DataDir, configFilename))
	if err != nil {
		t.Fatal(err)
	}
	var saved Config
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.BotToken != testBackupBotToken || saved.ChannelID != "-1001234567890" {
		t.Fatalf("saved config = %#v", saved)
	}
}

func TestSaveRejectsInvitationLinksInvalidIntervalsAndIncompleteEnabledConfig(t *testing.T) {
	manager, _, _ := newBackupTestManager(t, nil)
	tests := []struct {
		name   string
		values url.Values
	}{
		{
			name: "private invite link",
			values: url.Values{
				"bot_token": {testBackupBotToken}, "channel_id": {"https://t.me/+PrivateInvite"},
				"interval_minutes": {"60"},
			},
		},
		{
			name: "below minimum interval",
			values: url.Values{
				"bot_token": {testBackupBotToken}, "channel_id": {"@backup_channel"},
				"interval_minutes": {"14"},
			},
		},
		{
			name: "noninteger interval",
			values: url.Values{
				"bot_token": {testBackupBotToken}, "channel_id": {"@backup_channel"},
				"interval_minutes": {"15.5"},
			},
		},
		{
			name: "enabled without channel",
			values: url.Values{
				"bot_token": {testBackupBotToken}, "interval_minutes": {"60"}, "enabled": {"on"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := manager.Save(test.values); err == nil {
				t.Fatal("expected invalid backup Telegram configuration to be rejected")
			}
		})
	}
}

func TestReadConfigRejectsSymlink(t *testing.T) {
	manager, _, config := newBackupTestManager(t, nil)
	target := filepath.Join(config.DataDir, "other.json")
	if err := os.WriteFile(target, []byte(`{"interval_minutes":60}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, manager.configPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.readConfig(); err == nil {
		t.Fatal("expected symlinked backup bot configuration to be rejected")
	}
}

func TestManualBackupUploadsFullPythonCompatibleArchiveAndStoresStatus(t *testing.T) {
	var uploadedName, uploadedCaption, uploadedChat string
	var uploadedSize int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+testBackupBotToken+"/sendDocument" {
			t.Errorf("unexpected Telegram request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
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
				t.Errorf("next multipart part: %v", err)
				break
			}
			switch part.FormName() {
			case "chat_id":
				value, _ := io.ReadAll(part)
				uploadedChat = string(value)
			case "caption":
				value, _ := io.ReadAll(part)
				uploadedCaption = string(value)
			case "document":
				uploadedName = part.FileName()
				data, _ := io.ReadAll(part)
				uploadedSize = int64(len(data))
				if len(data) < 4 || string(data[:2]) != "PK" {
					t.Errorf("uploaded content is not a ZIP archive")
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":345}}`)
	}))
	defer upstream.Close()

	manager, store, _ := newBackupTestManager(t, telegram.NewClient(upstream.Client(), upstream.URL))
	if err := manager.Save(url.Values{
		"bot_token": {testBackupBotToken}, "channel_id": {"@backup_channel"},
		"interval_minutes": {"60"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Queue(context.Background()); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	manager.runCycle(context.Background(), now)

	if uploadedChat != "@backup_channel" || !strings.HasPrefix(uploadedName, "iranstock-full-backup-") || !strings.HasSuffix(uploadedName, ".zip") {
		t.Fatalf("uploaded document metadata: chat=%q filename=%q", uploadedChat, uploadedName)
	}
	if uploadedSize == 0 || !strings.Contains(uploadedCaption, "بک‌آپ کامل پنل") {
		t.Fatalf("uploaded file/caption missing: size=%d caption=%q", uploadedSize, uploadedCaption)
	}
	var sentAt, lastError string
	var queued bool
	if _, err := store.GetState(context.Background(), lastSentStateKey, &sentAt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetState(context.Background(), lastErrorStateKey, &lastError); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetState(context.Background(), manualRequestedStateKey, &queued); err != nil {
		t.Fatal(err)
	}
	if sentAt == "" || lastError != "" || queued {
		t.Fatalf("unexpected stored result: sent=%q error=%q queued=%v", sentAt, lastError, queued)
	}
	var next any
	found, err := store.GetState(context.Background(), nextRunStateKey, &next)
	if err != nil {
		t.Fatal(err)
	}
	if !found || next != nil {
		t.Fatalf("disabled schedule should clear next run, found=%v value=%#v", found, next)
	}
}

func TestSchedulerSetsFirstRunWithoutImmediateUpload(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer upstream.Close()
	manager, store, _ := newBackupTestManager(t, telegram.NewClient(upstream.Client(), upstream.URL))
	if err := manager.Save(url.Values{
		"bot_token": {testBackupBotToken}, "channel_id": {"@backup_channel"},
		"interval_minutes": {"60"}, "enabled": {"on"},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	manager.runCycle(context.Background(), now)
	if requests != 0 {
		t.Fatalf("first scheduler cycle should establish baseline, requests=%d", requests)
	}
	var next float64
	if found, err := store.GetState(context.Background(), nextRunStateKey, &next); err != nil || !found {
		t.Fatalf("next run not initialized: found=%v err=%v", found, err)
	}
	want := float64(now.Add(time.Hour).UnixNano()) / float64(time.Second)
	if next < want-0.01 || next > want+0.01 {
		t.Fatalf("next run = %.3f, want %.3f", next, want)
	}
}
func TestScheduledBackupFailureAlertsAndNextSuccessQueuesRecovery(t *testing.T) {
	ctx := context.Background()
	failing := true
	uploads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploads++
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+testBackupBotToken+"/sendDocument" {
			t.Errorf("unexpected Telegram request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if failing {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"ok":false,"error_code":403,"description":"Forbidden: bot is not an administrator"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":445}}`)
	}))
	defer upstream.Close()

	client := telegram.NewClient(upstream.Client(), upstream.URL)
	manager, store, _ := newBackupTestManager(t, client)
	manager.SetAlertReporter(managementalerts.New(store, nil, nil))
	if err := manager.Save(url.Values{
		"bot_token": {testBackupBotToken}, "channel_id": {"@backup_channel"},
		"interval_minutes": {"15"}, "enabled": {"on"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"alerts_enabled":          "1",
		"alerts_telegram_token":   "654321:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef",
		"alerts_telegram_chat_id": "@ops_alerts",
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Queue(ctx); err != nil {
		t.Fatal(err)
	}

	firstRun := time.Now()
	manager.runCycle(ctx, firstRun)
	if uploads != 1 {
		t.Fatalf("failed manual upload count=%d, want 1", uploads)
	}
	var lastError string
	if _, err := store.GetState(ctx, lastErrorStateKey, &lastError); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastError, "Forbidden: bot is not an administrator") {
		t.Fatalf("last error was not persisted: %q", lastError)
	}
	alertsAfterFailure, err := store.Alerts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(alertsAfterFailure) != 1 || alertsAfterFailure[0].Severity != "ERROR" ||
		alertsAfterFailure[0].EventKey != "panel.full_backup.telegram" ||
		!strings.Contains(alertsAfterFailure[0].Detail, "Forbidden: bot is not an administrator") {
		t.Fatalf("backup failure alert not queued correctly: %#v", alertsAfterFailure)
	}

	failing = false
	secondRun := time.Now().Add(16 * time.Minute)
	manager.runCycle(ctx, secondRun)
	if uploads != 2 {
		t.Fatalf("scheduled recovery upload count=%d, want 2", uploads)
	}
	if _, err := store.GetState(ctx, lastErrorStateKey, &lastError); err != nil {
		t.Fatal(err)
	}
	if lastError != "" {
		t.Fatalf("last error was not cleared after recovery: %q", lastError)
	}
	var lastSent string
	if _, err := store.GetState(ctx, lastSentStateKey, &lastSent); err != nil {
		t.Fatal(err)
	}
	if lastSent == "" {
		t.Fatal("successful retry did not persist last sent timestamp")
	}
	allAlerts, err := store.Alerts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(allAlerts) != 2 || allAlerts[0].Severity != "RECOVERY" ||
		allAlerts[0].EventKey != "panel.full_backup.telegram.recovered" ||
		allAlerts[0].Title != "ارسال بک‌آپ کامل دوباره موفق شد." ||
		allAlerts[1].Severity != "ERROR" {
		t.Fatalf("failure/recovery alert sequence is incorrect: %#v", allAlerts)
	}
}

func TestQueuedManualBackupRequestSurvivesManagerReconstruction(t *testing.T) {
	ctx := context.Background()
	uploads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploads++
		if r.URL.Path != "/bot"+testBackupBotToken+"/sendDocument" {
			t.Errorf("unexpected Telegram request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":446}}`)
	}))
	defer upstream.Close()

	client := telegram.NewClient(upstream.Client(), upstream.URL)
	manager, store, config := newBackupTestManager(t, client)
	if err := manager.Save(url.Values{
		"bot_token": {testBackupBotToken}, "channel_id": {"@backup_channel"},
		"interval_minutes": {"60"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Queue(ctx); err != nil {
		t.Fatal(err)
	}

	restartedManager := NewManager(store, config, client, nil)
	restartedManager.runCycle(ctx, time.Now())
	if uploads != 1 {
		t.Fatalf("persisted manual request produced %d uploads, want 1", uploads)
	}
	var queued bool
	if _, err := store.GetState(ctx, manualRequestedStateKey, &queued); err != nil {
		t.Fatal(err)
	}
	if queued {
		t.Fatal("manual request remained queued after successful delivery")
	}
}
