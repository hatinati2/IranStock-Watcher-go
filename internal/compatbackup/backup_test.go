package compatbackup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	_ "modernc.org/sqlite"
)

func TestGoExportUsesPythonFullBackupV1LayoutAndCanBeStagedAgain(t *testing.T) {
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
	if manifest.Contains["user_bot_database_was_present"] {
		t.Fatal("expected a schema-compatible empty user-bot DB for a Go-only install")
	}
	if manifest.Contains["user_bot_data_available"] {
		t.Fatal("empty user-bot DB unexpectedly claims to contain users")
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

	stageCfg := testConfig(filepath.Join(root, "target"), filepath.Join(root, "target", "iranstock.db"))
	staged, err := StagePythonBackup(ctx, raw, stageCfg)
	if err != nil {
		t.Fatalf("Go-exported ZIP cannot be re-imported: %v", err)
	}
	if _, err := os.Stat(staged.ManagerDBStagePath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staged.UserBotDBStagePath); err != nil {
		t.Fatal(err)
	}
	if staged.HasUserBotConfig {
		t.Fatal("Go-only backup should not invent a Python bot token/config")
	}
	script, err := os.ReadFile(staged.ApplyScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "systemctl stop") || !strings.Contains(string(script), "pre-restore") {
		t.Fatalf("offline apply script missing stop/rollback protection: %s", script)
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
		"SESSION_SECRET=\"secret-session-value-0123456789abcdef\"",
		"DB_PATH=\"" + managerTarget + "\"",
	} {
		if !strings.Contains(env, expected) {
			t.Fatalf("Go environment does not map Python settings %q:\n%s", expected, env)
		}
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
	ctx := context.Background()
	managerPath := filepath.Join(root, "python-manager.sqlite3")
	store, err := storage.Open(ctx, managerPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSettings(ctx, map[string]string{
		"telegram_token":             "123456:MANAGER_SECRET_TOKEN",
		"telegram_tsetmc_channel_id": "@observer_secret",
		"telegram_codal_channel_id":  "@codal_secret",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EnqueueMessage(ctx, storage.Message{
		Source: "tsetmc", ExternalID: "event-1", Symbol: "فولاد", Title: "عنوان محفوظ",
	}, []string{"telegram:@observer_secret"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	managerBytes, err := storage.SnapshotSQLiteFile(ctx, managerPath, root)
	if err != nil {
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
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := userDB.Exec("INSERT INTO user_bot_users(telegram_user_id,chat_id,username,first_name,access_state,created_at,last_seen_at) VALUES(998877665,998877665,'member','Member','active',?,?)", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_memberships(telegram_user_id,channel_id,member_status,is_member,checked_at,valid_until) VALUES(998877665,'@private_required_channel','member',1,?,9999999999)", now); err != nil {
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_symbols(telegram_user_id,ins_code,symbol,name,flow,added_at) VALUES(998877665,'ins-1','فملی','ملی مس','بورس',?)", now); err != nil {
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_user_state(telegram_user_id,key,value,updated_at) VALUES(998877665,'temporary','action',?)", now); err != nil {
		t.Fatal(err)
	}
	if _, err := userDB.Exec("INSERT INTO user_bot_messages(source,external_id,ins_code,symbol,title,body,published_at,url,published_epoch,created_at) VALUES('tsetmc','user-event-1','ins-1','فملی','پیام کاربران','','1405/09/20','',1790000000,?)", now); err != nil {
		t.Fatal(err)
	}
	result, err := userDB.Exec("INSERT INTO user_bot_messages(source,external_id,ins_code,symbol,title,created_at) VALUES('tsetmc','user-delivery-1','ins-1','فملی','صف ارسال',?)", now)
	if err != nil {
		t.Fatal(err)
	}
	messageID, _ := result.LastInsertId()
	if _, err := userDB.Exec("INSERT INTO user_bot_deliveries(message_id,telegram_user_id,status,attempts,next_attempt,eligible_after,last_error,sent_at) VALUES(?,998877665,'pending',0,0,0,'','')", messageID); err != nil {
		t.Fatal(err)
	}
	if err := userDB.Close(); err != nil {
		t.Fatal(err)
	}
	userBytes, err := storage.SnapshotSQLiteFile(ctx, userPath, root)
	if err != nil {
		t.Fatal(err)
	}

	config := []byte("USER_BOT_TOKEN=654321:USERBOT_SECRET_TOKEN\nUSER_BOT_REQUIRED_CHANNEL=@private_required_channel\nUSER_BOT_JOIN_URL=https://t.me/private_required_channel\nUSER_BOT_DB_PATH=/old/server/user-bot.sqlite3\n")
	env, err := json.Marshal(map[string]string{
		"APP_PORT": "8085", "PANEL_PATH": "private-panel-path",
		"ADMIN_USER": "secret-admin", "ADMIN_PASSWORD_HASH": "pbkdf2:sha256:1000$c2FsdC1mb3ItdGVzdA$ea2a46a40bae1934b62177e39d7ed83612f46b20d01b0e4c4552fc0fee95455e",
		"SESSION_SECRET": "secret-session-value-0123456789abcdef", "DATA_DIR": "/old/server/data",
		"DB_PATH": "/old/server/data/manager.sqlite3", "TZ": "Asia/Tehran",
		"USER_BOT_DB_PATH": "/old/server/data/user-bot.sqlite3",
	})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		ManagerDBMember: managerBytes, UserBotDBMember: userBytes,
		UserBotConfigMember: config, PanelEnvMember: env,
	}
	digests := make(map[string]FileDigest, len(files))
	for name, data := range files {
		sum := sha256.Sum256(data)
		digests[name] = FileDigest{Size: len(data), SHA256: hex.EncodeToString(sum[:])}
	}
	manifest := Manifest{
		Format: Format, Version: Version, CreatedAt: now, AppVersion: "python-test-build",
		Contains: map[string]bool{
			"manager_database": true, "user_bot_database": true,
			"manager_environment": true, "user_bot_credentials_and_channel": true,
		},
		Files: digests,
	}
	manifestBytes, _ := json.Marshal(manifest)
	files[ManifestMember] = manifestBytes
	return zipMembers(t, files)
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
