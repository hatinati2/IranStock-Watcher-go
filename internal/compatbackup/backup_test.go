package compatbackup

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/auth"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	_ "modernc.org/sqlite"
)

func TestGoExportUsesPythonFullBackupV1LayoutAndPythonReaderAcceptsIt(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	managerPath := filepath.Join(root, "iranstock.db")
	store, err := storage.Open(ctx, managerPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveSettings(ctx, map[string]string{
		"telegram_token": "123456:MARKET_BOT_TOKEN_SECRET",
		"start_date":     "1405/09/25",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EnqueueMessage(ctx, storage.Message{
		Source: "tsetmc", ExternalID: "exported-1", Symbol: "فولاد",
		Title: "عنوان محفوظ", Body: "شرح", PublishedAt: "1405/09/25",
	}, []string{"telegram:@market_room"}); err != nil {
		t.Fatal(err)
	}

	cfg := testConfig(root, managerPath)
	cfg.CurrentEnv = map[string]string{
		"HTTP_ADDR":           "0.0.0.0:8085",
		"PANEL_PATH":          "/iranstock",
		"ADMIN_USER":          "go-admin",
		"ADMIN_PASSWORD_HASH": "pbkdf2:sha256:1000$c2FsdC1mb3ItdGVzdA$ea2a46a40bae1934b62177e39d7ed83612f46b20d01b0e4c4552fc0fee95455e",
		"SESSION_SECRET":      "0123456789abcdef0123456789abcdef",
		"TZ":                  "Asia/Tehran",
	}
	raw, err := CreatePythonCompatibleBackup(ctx, store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 4 || string(raw[:2]) != "PK" {
		t.Fatal("export is not a ZIP archive")
	}
	manifest, err := ValidatePythonCompatibleBackup(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ManagerDBMember, UserBotDBMember, PanelEnvMember} {
		if _, ok := manifest.Files[name]; !ok {
			t.Fatalf("Python full backup member missing from manifest: %s", name)
		}
	}
	if manifest.Format != "iranstock-full-instance" || manifest.Version != 1 {
		t.Fatalf("unexpected compatible manifest: %#v", manifest)
	}
	if len(manifest.Contains) != 4 ||
		!manifest.Contains["manager_database"] ||
		!manifest.Contains["user_bot_database"] ||
		!manifest.Contains["manager_environment"] ||
		manifest.Contains["user_bot_credentials_and_channel"] {
		t.Fatalf("manifest contains fields do not match Python v1 contract: %#v", manifest.Contains)
	}

	files := unzipMembers(t, raw)
	var pythonEnv map[string]string
	if err := json.Unmarshal(files[PanelEnvMember], &pythonEnv); err != nil {
		t.Fatal(err)
	}
	if pythonEnv["APP_PORT"] != "8085" || pythonEnv["PANEL_PATH"] != "iranstock" ||
		pythonEnv["ADMIN_USER"] != "go-admin" ||
		pythonEnv["DB_PATH"] != managerPath {
		t.Fatalf("Go export did not map to Python panel environment: %#v", pythonEnv)
	}
	if _, ok := pythonEnv["USER_BOT_DB_PATH"]; !ok {
		t.Fatal("Python-compatible environment lacks USER_BOT_DB_PATH")
	}

	archivePath := filepath.Join(root, "go-export.zip")
	if err := os.WriteFile(archivePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	pythonOutput := runPythonReference(t, "validate_backup.py", archivePath)
	var pythonValidation struct {
		Format   string          `json:"format"`
		Version  int             `json:"version"`
		Files    []string        `json:"files"`
		Contains map[string]bool `json:"contains"`
	}
	if err := json.Unmarshal(pythonOutput, &pythonValidation); err != nil {
		t.Fatalf("Python reference reader returned invalid JSON: %v: %s", err, pythonOutput)
	}
	if pythonValidation.Format != Format || pythonValidation.Version != Version ||
		len(pythonValidation.Files) != 4 || len(pythonValidation.Contains) != 4 {
		t.Fatalf("Python reference reader rejected Go's contract: %#v", pythonValidation)
	}

	stageCfg := testConfig(filepath.Join(root, "target"), filepath.Join(root, "target", "iranstock.db"))
	staged, err := StagePythonBackup(ctx, raw, stageCfg)
	if err != nil {
		t.Fatalf("Go-exported ZIP cannot be re-imported: %v", err)
	}
	for _, path := range []string{staged.ManagerDBStagePath, staged.UserBotDBStagePath, staged.UserBotConfigStagePath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected staging file %q: %v", path, err)
		}
	}
	if staged.HasUserBotConfig {
		t.Fatal("Go-only backup should not invent a Python bot token/config")
	}
	configBytes, err := os.ReadFile(staged.UserBotConfigStagePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(configBytes), "USER_BOT_DB_PATH="+stageCfg.UserBotDBPath) ||
		strings.Contains(string(configBytes), "USER_BOT_TOKEN=") {
		t.Fatalf("missing-config compatibility stub is unsafe or incomplete: %s", configBytes)
	}
	script, err := os.ReadFile(staged.ApplyScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "systemctl stop") ||
		!strings.Contains(string(script), "pre-restore") ||
		!strings.Contains(string(script), "restore-user-bot.env") {
		t.Fatalf("offline apply script missing stop/rollback/config installation: %s", script)
	}
}

func TestPythonFullBackupCanBeImportedIntoGoAndPreservesDormantUserBotData(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	pythonBackup := buildPythonFullBackupFixture(t, root)
	managerTarget := filepath.Join(root, "go-target", "iranstock.db")
	store, err := storage.Open(ctx, managerTarget)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{"custom_local_setting": "keep-live"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	liveBefore, err := os.ReadFile(managerTarget)
	if err != nil {
		t.Fatal(err)
	}

	cfg := testConfig(filepath.Join(root, "go-target"), managerTarget)
	result, err := StagePythonBackup(ctx, pythonBackup, cfg)
	if err != nil {
		t.Fatalf("Python full backup was rejected by Go importer: %v", err)
	}
	if result.StageID == "" || !result.HasUserBotConfig {
		t.Fatalf("unexpected staging result: %#v", result)
	}

	envBytes, err := os.ReadFile(result.GoEnvStagePath)
	if err != nil {
		t.Fatal(err)
	}
	env := string(envBytes)
	for _, expected := range []string{
		"HTTP_ADDR=\"0.0.0.0:8085\"",
		"PANEL_PATH=\"/private-panel-path\"",
		"ADMIN_USER=\"secret-admin\"",
		"DB_PATH=\"" + managerTarget + "\"",
	} {
		if !strings.Contains(env, expected) {
			t.Fatalf("Go environment does not map Python settings %q:\n%s", expected, env)
		}
	}

	var restoredSessionSecret string
	for _, line := range strings.Split(env, "\n") {
		if strings.HasPrefix(line, "SESSION_SECRET=") {
			value, err := strconv.Unquote(strings.TrimPrefix(line, "SESSION_SECRET="))
			if err != nil {
				t.Fatalf("SESSION_SECRET is not safely quoted: %v", err)
			}
			restoredSessionSecret = value
			break
		}
	}
	if len(restoredSessionSecret) < 32 || restoredSessionSecret == "secret-session-value" {
		t.Fatalf("weak Python session secret was not rotated for Go: %q", restoredSessionSecret)
	}

	configBytes, err := os.ReadFile(result.UserBotConfigStagePath)
	if err != nil {
		t.Fatal(err)
	}
	config := string(configBytes)
	if !strings.Contains(config, "USER_BOT_TOKEN=654321:USERBOT_SECRET_TOKEN") ||
		!strings.Contains(config, "USER_BOT_DB_PATH="+cfg.UserBotDBPath) {
		t.Fatalf("Python user-bot config was not preserved/repointed: %s", config)
	}

	manager, err := storage.Open(ctx, result.ManagerDBStagePath)
	if err != nil {
		t.Fatalf("Go storage cannot open restored Python manager database: %v", err)
	}
	values, err := manager.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if values["telegram_token"] != "123456:MANAGER_SECRET_TOKEN" {
		t.Fatal("manager Telegram token was lost")
	}
	messages, err := manager.Messages(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].ExternalID != "event-1" {
		t.Fatalf("market message history was not preserved: %#v", messages)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	managerSQL, err := sql.Open("sqlite", result.ManagerDBStagePath)
	if err != nil {
		t.Fatal(err)
	}
	var deliveryStatus string
	if err := managerSQL.QueryRow("SELECT status FROM deliveries").Scan(&deliveryStatus); err != nil {
		t.Fatal(err)
	}
	if deliveryStatus != "skipped" {
		t.Fatalf("pending market delivery should be suppressed after restore, got %q", deliveryStatus)
	}
	var monitorEnabled, userBotExpected string
	if err := managerSQL.QueryRow("SELECT value FROM state WHERE key='monitor_enabled'").Scan(&monitorEnabled); err != nil {
		t.Fatal(err)
	}
	if err := managerSQL.QueryRow("SELECT value FROM state WHERE key='alerts_user_bot_expected_running'").Scan(&userBotExpected); err != nil {
		t.Fatal(err)
	}
	if monitorEnabled != "false" || userBotExpected != "false" {
		t.Fatalf("restored workers should remain stopped: monitor=%q user_bot=%q", monitorEnabled, userBotExpected)
	}
	var alertStatus, alertError string
	var alertAttempts int
	if err := managerSQL.QueryRow("SELECT status,attempts,last_error FROM alert_outbox").Scan(&alertStatus, &alertAttempts, &alertError); err != nil {
		t.Fatal(err)
	}
	if alertStatus != "skipped" || alertAttempts != 1 || !strings.Contains(alertError, "suppressed") {
		t.Fatalf("pending manager alert was not safely suppressed: %s/%d %q", alertStatus, alertAttempts, alertError)
	}
	_ = managerSQL.Close()

	userDB, err := sql.Open("sqlite", result.UserBotDBStagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer userDB.Close()
	var users, symbols, memberships, userDeliveries int
	var accessState, userDeliveryStatus string
	if err := userDB.QueryRow("SELECT COUNT(*) FROM user_bot_users").Scan(&users); err != nil {
		t.Fatal(err)
	}
	if err := userDB.QueryRow("SELECT COUNT(*) FROM user_bot_symbols").Scan(&symbols); err != nil {
		t.Fatal(err)
	}
	if err := userDB.QueryRow("SELECT COUNT(*) FROM user_bot_memberships").Scan(&memberships); err != nil {
		t.Fatal(err)
	}
	if err := userDB.QueryRow("SELECT access_state FROM user_bot_users WHERE telegram_user_id=998877665").Scan(&accessState); err != nil {
		t.Fatal(err)
	}
	if err := userDB.QueryRow("SELECT COUNT(*) FROM user_bot_deliveries").Scan(&userDeliveries); err != nil {
		t.Fatal(err)
	}
	if err := userDB.QueryRow("SELECT status FROM user_bot_deliveries").Scan(&userDeliveryStatus); err != nil {
		t.Fatal(err)
	}
	if users != 1 || symbols != 1 || memberships != 0 || accessState != "pending" ||
		userDeliveries != 1 || userDeliveryStatus != "skipped" {
		t.Fatalf("unexpected imported user-bot state: users=%d symbols=%d memberships=%d access=%s deliveries=%d/%s",
			users, symbols, memberships, accessState, userDeliveries, userDeliveryStatus)
	}

	// Simulate the installed Go paths after applying staging, then export again.
	roundTripRoot := filepath.Join(root, "roundtrip-go")
	if err := os.MkdirAll(roundTripRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	roundTripManagerPath := filepath.Join(roundTripRoot, "iranstock.db")
	roundTripUserPath := filepath.Join(roundTripRoot, "user-bot.sqlite3")
	roundTripConfigPath := filepath.Join(roundTripRoot, "user-bot.env")
	managerSnapshot, err := storage.SnapshotSQLiteFile(ctx, result.ManagerDBStagePath, roundTripRoot)
	if err != nil {
		t.Fatal(err)
	}
	userSnapshot, err := storage.SnapshotSQLiteFile(ctx, result.UserBotDBStagePath, roundTripRoot)
	if err != nil {
		t.Fatal(err)
	}
	configForRoundTrip, err := os.ReadFile(result.UserBotConfigStagePath)
	if err != nil {
		t.Fatal(err)
	}
	for target, data := range map[string][]byte{
		roundTripManagerPath: managerSnapshot,
		roundTripUserPath:    userSnapshot,
		roundTripConfigPath:  configForRoundTrip,
	} {
		if err := os.WriteFile(target, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	roundTripStore, err := storage.Open(ctx, roundTripManagerPath)
	if err != nil {
		t.Fatal(err)
	}
	roundTripCfg := testConfig(roundTripRoot, roundTripManagerPath)
	roundTripCfg.DataDir = roundTripRoot
	roundTripCfg.UserBotDBPath = roundTripUserPath
	roundTripCfg.UserBotConfigPath = roundTripConfigPath
	roundTripZIP, err := CreatePythonCompatibleBackup(ctx, roundTripStore, roundTripCfg)
	if err != nil {
		_ = roundTripStore.Close()
		t.Fatalf("Go could not re-export the Python user-bot sidecar: %v", err)
	}
	if err := roundTripStore.Close(); err != nil {
		t.Fatal(err)
	}
	roundTripArchivePath := filepath.Join(roundTripRoot, "roundtrip-go.zip")
	if err := os.WriteFile(roundTripArchivePath, roundTripZIP, 0o600); err != nil {
		t.Fatal(err)
	}
	pythonOutput := runPythonReference(t, "validate_backup.py", roundTripArchivePath)
	var pythonValidation struct {
		Format   string          `json:"format"`
		Version  int             `json:"version"`
		Files    []string        `json:"files"`
		Contains map[string]bool `json:"contains"`
	}
	if err := json.Unmarshal(pythonOutput, &pythonValidation); err != nil {
		t.Fatalf("Python could not validate the Go re-export: %v: %s", err, pythonOutput)
	}
	if !pythonValidation.Contains["user_bot_credentials_and_channel"] ||
		len(pythonValidation.Files) != 5 {
		t.Fatalf("Go re-export did not retain the user-bot config member: %#v", pythonValidation)
	}
	roundTripFiles := unzipMembers(t, roundTripZIP)
	roundTripConfigText := string(roundTripFiles[UserBotConfigMember])
	if !strings.Contains(roundTripConfigText, "USER_BOT_TOKEN=654321:USERBOT_SECRET_TOKEN") {
		t.Fatal("Python user-bot token/config was lost during Go -> Python re-export")
	}
	if !strings.Contains(roundTripConfigText, "USER_BOT_DB_PATH="+roundTripUserPath) {
		t.Fatalf("Go re-export retained the old Python database path: %s", roundTripConfigText)
	}
	roundTripUserDB, err := sql.Open("sqlite", filepath.Join(roundTripRoot, "user-bot.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	var roundTripUsers, roundTripSymbols int
	if err := roundTripUserDB.QueryRow("SELECT COUNT(*) FROM user_bot_users").Scan(&roundTripUsers); err != nil {
		_ = roundTripUserDB.Close()
		t.Fatal(err)
	}
	if err := roundTripUserDB.QueryRow("SELECT COUNT(*) FROM user_bot_symbols WHERE telegram_user_id=998877665").Scan(&roundTripSymbols); err != nil {
		_ = roundTripUserDB.Close()
		t.Fatal(err)
	}
	_ = roundTripUserDB.Close()
	if roundTripUsers != 1 || roundTripSymbols != 1 {
		t.Fatalf("Python user-bot records were lost after the full round trip: users=%d symbols=%d", roundTripUsers, roundTripSymbols)
	}

	liveAfter, err := os.ReadFile(managerTarget)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(liveBefore, liveAfter) {
		t.Fatal("staging a Python backup modified the live Go database")
	}
}

func TestCrossBackupRejectsTamperedChecksumAndIncompleteArchive(t *testing.T) {
	root := t.TempDir()
	raw := buildPythonFullBackupFixture(t, root)
	original := unzipMembers(t, raw)
	changed := append([]byte(nil), original[ManagerDBMember]...)
	changed[len(changed)-1] ^= 0x01
	original[ManagerDBMember] = changed
	tampered := zipMembers(t, original)
	if _, err := ValidatePythonCompatibleBackup(tampered); err == nil {
		t.Fatal("tampered manager DB was accepted despite stale SHA-256 manifest")
	}

	delete(original, UserBotDBMember)
	incomplete := zipMembers(t, original)
	if _, err := ValidatePythonCompatibleBackup(incomplete); err == nil {
		t.Fatal("incomplete full backup was accepted")
	}
}

func TestEmptyPythonUserBotDatabaseHasRequiredFullBackupTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user-bot.sqlite3")
	if _, err := createEmptyUserBotDB(path); err != nil {
		t.Fatal(err)
	}
	if err := validateSQLite(path, userBotTables); err != nil {
		t.Fatal(err)
	}
}

func buildPythonFullBackupFixture(t *testing.T, root string) []byte {
	t.Helper()
	managerPath := filepath.Join(root, "python-manager.sqlite3")
	manager, err := sql.Open("sqlite", managerPath)
	if err != nil {
		t.Fatal(err)
	}
	manager.SetMaxOpenConns(1)
	managerSchema := []string{
		"CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)",
		"CREATE TABLE watchlist (ins_code TEXT PRIMARY KEY, symbol TEXT NOT NULL, name TEXT DEFAULT '', flow TEXT DEFAULT '', added_at TEXT NOT NULL)",
		"CREATE TABLE state (key TEXT PRIMARY KEY, value TEXT NOT NULL)",
		"CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, source TEXT NOT NULL, external_id TEXT NOT NULL, symbol TEXT NOT NULL, title TEXT NOT NULL, body TEXT DEFAULT '', published_at TEXT DEFAULT '', url TEXT DEFAULT '', created_at TEXT NOT NULL, UNIQUE(source,external_id))",
		"CREATE TABLE deliveries (id INTEGER PRIMARY KEY AUTOINCREMENT, message_id INTEGER NOT NULL, destination TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0, next_attempt REAL NOT NULL DEFAULT 0, last_error TEXT DEFAULT '', sent_at TEXT DEFAULT '', UNIQUE(message_id,destination), FOREIGN KEY(message_id) REFERENCES messages(id) ON DELETE CASCADE)",
		"CREATE INDEX idx_messages_created ON messages(id DESC)",
		"CREATE INDEX idx_deliveries_pending ON deliveries(status,next_attempt)",
		"CREATE TABLE alert_outbox (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT NOT NULL, event_key TEXT NOT NULL, severity TEXT NOT NULL, title TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0, next_attempt REAL NOT NULL DEFAULT 0, sent_at TEXT DEFAULT '', last_error TEXT DEFAULT '')",
		"CREATE INDEX idx_alert_outbox_pending ON alert_outbox(status,next_attempt,id)",
	}
	for _, statement := range managerSchema {
		if _, err := manager.Exec(statement); err != nil {
			_ = manager.Close()
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = manager.Exec("INSERT INTO settings(key,value) VALUES('telegram_token','123456:MANAGER_SECRET_TOKEN'),('telegram_tsetmc_channel_id','@observer_secret'),('telegram_codal_channel_id','@codal_secret'),('telegram_proxy','socks5://backup-user:backup-password@example.test:1080')")
	if err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	if _, err := manager.Exec("INSERT INTO watchlist(ins_code,symbol,name,flow,added_at) VALUES('ins-1','فولاد','فولاد مبارکه','بورس',?)", now); err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	if _, err := manager.Exec("INSERT INTO state(key,value) VALUES('monitor_enabled','true'),('alerts_user_bot_expected_running','true')"); err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	messageResult, err := manager.Exec("INSERT INTO messages(source,external_id,symbol,title,body,published_at,url,created_at) VALUES('tsetmc','event-1','فولاد','عنوان محفوظ','متن','1405/09/20','https://example.test',?)", now)
	if err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	messageID, err := messageResult.LastInsertId()
	if err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	if _, err := manager.Exec("INSERT INTO deliveries(message_id,destination,status,attempts) VALUES(?,'111222333','pending',0)", messageID); err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	if _, err := manager.Exec("INSERT INTO alert_outbox(created_at,event_key,severity,title,detail,status,attempts,next_attempt) VALUES(?,'python.fixture','ERROR','old alert','old detail','pending',0,0)", now); err != nil {
		_ = manager.Close()
		t.Fatal(err)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}

	userPath := filepath.Join(root, "python-user-bot.sqlite3")
	if _, err := createEmptyUserBotDB(userPath); err != nil {
		t.Fatal(err)
	}
	userDB, err := sql.Open("sqlite", userPath)
	if err != nil {
		t.Fatal(err)
	}
	userDB.SetMaxOpenConns(1)
	if _, err := userDB.Exec("PRAGMA foreign_keys=ON"); err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_users(telegram_user_id,chat_id,username,first_name,access_state,created_at,last_seen_at) VALUES(998877665,998877665,'backup_user','کاربر پشتیبان','active',?,?)", now, now); err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_memberships(telegram_user_id,channel_id,member_status,is_member,checked_at,valid_until) VALUES(998877665,'@private_required_channel','member',1,?,9999999999)", now); err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_symbols(telegram_user_id,ins_code,symbol,name,flow,added_at) VALUES(998877665,'ins-user-1','فملی','ملی صنایع مس ایران','بورس',?)", now); err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_user_state(telegram_user_id,key,value,updated_at) VALUES(998877665,'temporary','action',?)", now); err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_messages(source,external_id,ins_code,symbol,title,body,published_at,url,published_epoch,created_at) VALUES('tsetmc','user-event-1','ins-user-1','فملی','پیام کاربران','','1405/09/20','',1790000000,?)", now); err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	userMessage, err := userDB.Exec("INSERT INTO user_bot_messages(source,external_id,ins_code,symbol,title,created_at) VALUES('tsetmc','user-delivery-1','ins-user-1','فملی','صف ارسال',?)", now)
	if err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	userMessageID, err := userMessage.LastInsertId()
	if err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_deliveries(message_id,telegram_user_id,status,attempts,next_attempt,eligible_after,last_error,sent_at) VALUES(?,998877665,'pending',0,0,0,'','')", userMessageID); err != nil {
		_ = userDB.Close()
		t.Fatal(err)
	}
	if err := userDB.Close(); err != nil {
		t.Fatal(err)
	}

	configPath := filepath.Join(root, "user-bot.env")
	config := []byte("USER_BOT_TOKEN=654321:USERBOT_SECRET_TOKEN\nUSER_BOT_REQUIRED_CHANNEL=@private_required_channel\nUSER_BOT_JOIN_URL=https://t.me/private_required_channel\nUSER_BOT_TSETMC_INTERVAL=45\nUSER_BOT_CODAL_INTERVAL=180\nUSER_BOT_DB_PATH=/old/server/user-bot.sqlite3\nUSER_BOT_LOG_LEVEL=INFO\n")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		t.Fatal(err)
	}
	passwordHash, err := auth.HashPassword("reference-backup-password")
	if err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{
		"APP_PORT":            "8085",
		"PANEL_PATH":          "private-panel-path",
		"ADMIN_USER":          "secret-admin",
		"ADMIN_PASSWORD_HASH": passwordHash,
		"SESSION_SECRET":      "secret-session-value",
		"DATA_DIR":            "/old/server/data",
		"DB_PATH":             managerPath,
		"TZ":                  "Asia/Tehran",
		"USER_BOT_DB_PATH":    userPath,
	}
	envBytes, err := json.Marshal(environment)
	if err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(root, "python-environment.json")
	if err := os.WriteFile(envPath, envBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(root, "python-full-backup.zip")
	runPythonReference(t, "create_backup.py",
		managerPath, userPath, configPath, envPath, "python-test-build", outputPath,
	)
	raw, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePythonCompatibleBackup(raw); err != nil {
		t.Fatalf("actual Python full_backup.py output did not pass the Go reader: %v", err)
	}
	return raw
}

func pythonReferenceDir(t *testing.T) string {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate Python reference testdata")
	}
	return filepath.Join(filepath.Dir(source), "testdata", "python_reference")
}

func runPythonReference(t *testing.T, script string, args ...string) []byte {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed; Python full-backup reference integration test skipped")
	}
	commandArgs := append([]string{filepath.Join(pythonReferenceDir(t), script)}, args...)
	output, err := exec.Command(python, commandArgs...).CombinedOutput()
	if err != nil {
		t.Fatalf("Python full_backup.py reference %s failed: %v\n%s", script, err, output)
	}
	return output
}

func testConfig(root, managerDBPath string) Config {
	absRoot, _ := filepath.Abs(root)
	absManager, _ := filepath.Abs(managerDBPath)
	dataDir := filepath.Dir(absManager)
	return Config{
		ManagerDBPath: absManager, DataDir: dataDir,
		UserBotDBPath:     filepath.Join(dataDir, "user-bot.sqlite3"),
		UserBotConfigPath: filepath.Join(dataDir, "user-bot.env"),
		GoEnvFile:         filepath.Join(absRoot, "etc", "iranstock-watcher-go.env"),
		RestoreRoot:       filepath.Join(dataDir, "restore-staging"),
		ServiceName:       "iranstock-watcher-go",
		ServiceUser:       "iranstock-go",
		ServiceGroup:      "iranstock-go",
		CurrentEnv: map[string]string{
			"HTTP_ADDR":           "0.0.0.0:8080",
			"PANEL_PATH":          "/iranstock",
			"ADMIN_USER":          "go-admin",
			"ADMIN_PASSWORD_HASH": "pbkdf2:sha256:1000$c2FsdC1mb3ItdGVzdA$ea2a46a40bae1934b62177e39d7ed83612f46b20d01b0e4c4552fc0fee95455e",
			"SESSION_SECRET":      "0123456789abcdef0123456789abcdef",
			"TZ":                  "Asia/Tehran",
		},
	}
}

func unzipMembers(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte)
	for _, entry := range reader.File {
		r, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name] = data
	}
	return files
}

func zipMembers(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var output bytes.Buffer
	zw := zip.NewWriter(&output)
	for name, data := range files {
		writer, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}
