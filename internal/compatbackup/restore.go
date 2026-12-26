package compatbackup

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hatinati2/IranStock-Watcher-go/internal/auth"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	_ "modernc.org/sqlite"
)

// StagePythonBackup validates a backup made by Python full_backup.py or the Go
// exporter. It stages both databases and a mapped Go environment; live files
// and running services are never modified by this function.
func StagePythonBackup(ctx context.Context, raw []byte, cfg Config) (RestoreResult, error) {
	if err := ctx.Err(); err != nil {
		return RestoreResult{}, err
	}
	if err := cfg.validatePaths(); err != nil {
		return RestoreResult{}, err
	}
	contents, err := readArchive(raw)
	if err != nil {
		return RestoreResult{}, err
	}
	tempDir, err := os.MkdirTemp("", "iranstock-restore-validate-*")
	if err != nil {
		return RestoreResult{}, fmt.Errorf("create restore validation workspace: %w", err)
	}
	defer os.RemoveAll(tempDir)

	managerData, err := prepareManagerDatabase(contents.files[ManagerDBMember], tempDir)
	if err != nil {
		return RestoreResult{}, err
	}
	userBotData, err := prepareUserBotDatabase(contents.files[UserBotDBMember], tempDir)
	if err != nil {
		return RestoreResult{}, err
	}
	pythonEnv, err := decodePythonEnvironment(contents.files[PanelEnvMember])
	if err != nil {
		return RestoreResult{}, err
	}
	goEnv, err := renderGoEnvironment(pythonEnv, cfg)
	if err != nil {
		return RestoreResult{}, err
	}
	configData, hasConfig := contents.files[UserBotConfigMember]
	configData, err = repointUserBotConfig(configData, cfg.UserBotDBPath)
	if err != nil {
		return RestoreResult{}, err
	}

	if err := os.MkdirAll(cfg.RestoreRoot, 0o700); err != nil {
		return RestoreResult{}, fmt.Errorf("create restore staging root: %w", err)
	}
	info, err := os.Lstat(cfg.RestoreRoot)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return RestoreResult{}, backupError("مسیر staging بازیابی امن نیست.")
	}
	stageDir, err := os.MkdirTemp(cfg.RestoreRoot, "restore-")
	if err != nil {
		return RestoreResult{}, fmt.Errorf("create restore stage: %w", err)
	}
	if err := os.Chmod(stageDir, 0o700); err != nil {
		_ = os.RemoveAll(stageDir)
		return RestoreResult{}, err
	}

	result := RestoreResult{
		StageID: filepath.Base(stageDir), StageDir: stageDir,
		ManagerDBStagePath:     filepath.Join(stageDir, "restore-manager.sqlite3"),
		UserBotDBStagePath:     filepath.Join(stageDir, "restore-user-bot.sqlite3"),
		UserBotConfigStagePath: filepath.Join(stageDir, "restore-user-bot.env"),
		GoEnvStagePath:         filepath.Join(stageDir, "iranstock-watcher-go.env"),
		ApplyScriptPath:        filepath.Join(stageDir, "apply-restore.sh"),
		CreatedAt:              contents.manifest.CreatedAt,
		AppVersion:             contents.manifest.AppVersion,
		HasUserBotConfig:       hasConfig,
	}
	cleanup := func() { _ = os.RemoveAll(stageDir) }
	files := map[string][]byte{
		result.ManagerDBStagePath: managerData,
		result.UserBotDBStagePath: userBotData,
		result.GoEnvStagePath:     goEnv,
	}
	for target, data := range files {
		if err := writeExclusive(target, data, 0o600); err != nil {
			cleanup()
			return RestoreResult{}, err
		}
	}
	if err := writeExclusive(result.UserBotConfigStagePath, configData, 0o600); err != nil {
		cleanup()
		return RestoreResult{}, err
	}
	script := renderApplyScript(result, cfg)
	if err := writeExclusive(result.ApplyScriptPath, []byte(script), 0o700); err != nil {
		cleanup()
		return RestoreResult{}, err
	}
	stageManifest := map[string]any{
		"source_format":       contents.manifest.Format,
		"source_version":      contents.manifest.Version,
		"source_created_at":   contents.manifest.CreatedAt,
		"source_app_version":  contents.manifest.AppVersion,
		"source_contains":     contents.manifest.Contains,
		"has_user_bot_config": hasConfig,
		"live_files_replaced": false,
	}
	manifestBytes, _ := json.MarshalIndent(stageManifest, "", "  ")
	if err := writeExclusive(filepath.Join(stageDir, "restore-plan.json"), append(manifestBytes, '\n'), 0o600); err != nil {
		cleanup()
		return RestoreResult{}, err
	}
	return result, nil
}

func decodePythonEnvironment(raw []byte) (map[string]string, error) {
	var values map[string]string
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return nil, backupError("تنظیمات محیطی بک‌آپ Python قابل خواندن نیست.")
	}
	allowed := map[string]bool{
		"APP_PORT": true, "PANEL_PATH": true, "ADMIN_USER": true,
		"ADMIN_PASSWORD_HASH": true, "SESSION_SECRET": true, "DATA_DIR": true,
		"DB_PATH": true, "TZ": true, "USER_BOT_DB_PATH": true,
	}
	for key, value := range values {
		if !allowed[key] || len(value) > 4096 || hasControlChars(value) {
			return nil, backupError("متغیر محیطی " + key + " در بک‌آپ Python مجاز نیست.")
		}
	}
	for _, key := range []string{"APP_PORT", "PANEL_PATH", "ADMIN_USER", "ADMIN_PASSWORD_HASH", "SESSION_SECRET"} {
		if strings.TrimSpace(values[key]) == "" {
			return nil, backupError("مقدار ضروری " + key + " در بک‌آپ Python موجود نیست.")
		}
	}
	port, err := strconv.Atoi(values["APP_PORT"])
	if err != nil || port < 1 || port > 65535 {
		return nil, backupError("پورت پنل در بک‌آپ Python معتبر نیست.")
	}
	panel := strings.Trim(values["PANEL_PATH"], "/")
	if !panelPathPattern.MatchString(panel) {
		return nil, backupError("مسیر پنل داخل بک‌آپ Python معتبر نیست.")
	}
	if !adminUserPattern.MatchString(values["ADMIN_USER"]) {
		return nil, backupError("نام کاربری مدیر در بک‌آپ Python معتبر نیست.")
	}
	if err := auth.ValidatePasswordHash(values["ADMIN_PASSWORD_HASH"]); err != nil {
		return nil, backupError("قالب hash رمز مدیر در بک‌آپ Python توسط Go پشتیبانی نمی‌شود.")
	}
	if len(values["SESSION_SECRET"]) < 32 {
		rotated := make([]byte, 32)
		if _, err := rand.Read(rotated); err != nil {
			return nil, fmt.Errorf("generate Go session secret: %w", err)
		}
		values["SESSION_SECRET"] = hex.EncodeToString(rotated)
	}
	values["PANEL_PATH"] = "/" + panel
	if values["TZ"] == "" {
		values["TZ"] = "Asia/Tehran"
	}
	return values, nil
}

func renderGoEnvironment(pythonEnv map[string]string, cfg Config) ([]byte, error) {
	// The panel listener is intentionally bound to all IPv4 interfaces.
	goAddr := net.JoinHostPort("0.0.0.0", pythonEnv["APP_PORT"])
	values := map[string]string{
		"HTTP_ADDR":                   goAddr,
		"PANEL_PATH":                  pythonEnv["PANEL_PATH"],
		"ADMIN_USER":                  pythonEnv["ADMIN_USER"],
		"ADMIN_PASSWORD_HASH":         pythonEnv["ADMIN_PASSWORD_HASH"],
		"SESSION_SECRET":              pythonEnv["SESSION_SECRET"],
		"DATA_DIR":                    cfg.DataDir,
		"DB_PATH":                     cfg.ManagerDBPath,
		"USER_BOT_COMPAT_DB_PATH":     cfg.UserBotDBPath,
		"USER_BOT_COMPAT_CONFIG_PATH": cfg.UserBotConfigPath,
		"TZ":                          pythonEnv["TZ"],
	}
	keys := []string{
		"HTTP_ADDR", "PANEL_PATH", "ADMIN_USER", "ADMIN_PASSWORD_HASH",
		"SESSION_SECRET", "DATA_DIR", "DB_PATH",
		"USER_BOT_COMPAT_DB_PATH", "USER_BOT_COMPAT_CONFIG_PATH", "TZ",
	}
	var output strings.Builder
	for _, key := range keys {
		value := values[key]
		if hasControlChars(value) || len(value) > 4096 {
			return nil, backupError("مقدار متغیر " + key + " برای فایل محیطی Go معتبر نیست.")
		}
		output.WriteString(key)
		output.WriteByte('=')
		output.WriteString(systemdQuote(value))
		output.WriteByte('\n')
	}
	return []byte(output.String()), nil
}

func repointUserBotConfig(data []byte, dbPath string) ([]byte, error) {
	if !utf8.Valid(data) {
		return nil, backupError("فایل تنظیمات ربات کاربران با UTF-8 معتبر نیست.")
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := []string(nil)
	if normalized != "" {
		lines = strings.Split(normalized, "\n")
		if strings.HasSuffix(normalized, "\n") {
			lines = lines[:len(lines)-1]
		}
	}
	result := make([]string, 0, len(lines)+1)
	replaced := false
	for _, line := range lines {
		if strings.HasPrefix(line, "USER_BOT_DB_PATH=") {
			if replaced {
				return nil, backupError("مسیر دیتابیس در فایل تنظیمات ربات کاربران تکراری است.")
			}
			result = append(result, "USER_BOT_DB_PATH="+dbPath)
			replaced = true
		} else {
			result = append(result, line)
		}
	}
	if !replaced {
		result = append(result, "USER_BOT_DB_PATH="+dbPath)
	}
	return []byte(strings.Join(result, "\n") + "\n"), nil
}

func renderApplyScript(result RestoreResult, cfg Config) string {
	script := "#!/usr/bin/env bash\nset -Eeuo pipefail\numask 077\n\nSTAGE=@@STAGE@@\nMANAGER_DB=@@MANAGER_DB@@\nUSER_BOT_DB=@@USER_BOT_DB@@\nENV_FILE=@@ENV_FILE@@\nENV_CONFIG_TARGET=@@CONFIG_TARGET@@\nSERVICE=@@SERVICE@@\nSERVICE_USER=@@USER@@\nSERVICE_GROUP=@@GROUP@@\n\nSTOP_ATTEMPTED=0\nBACKUP_COMPLETE=0\nFILES_CHANGED=0\nROLLBACK_DIR=''\nTEMP_FILES=()\n\ndie() {\n  printf 'Restore aborted: %s\\n' \"$1\" >&2\n  return 1\n}\n\ndirectory_chain_safe() {\n  local dir=\"$1\"\n  [[ \"$dir\" == /* ]] || return 1\n  while [[ \"$dir\" != \"/\" ]]; do\n    [[ ! -L \"$dir\" ]] || return 1\n    if [[ -e \"$dir\" ]]; then\n      [[ -d \"$dir\" ]] || return 1\n    fi\n    dir=\"$(dirname -- \"$dir\")\"\n  done\n}\n\ntarget_path_safe() {\n  local path=\"$1\"\n  [[ \"$path\" == /* && \"$path\" != \"/\" ]] || return 1\n  [[ \"$path\" != *$'\\n'* && \"$path\" != *$'\\r'* ]] || return 1\n  case \"$path\" in\n    *'/../'*|*/..|*'/./'*|*/.) return 1 ;;\n  esac\n  directory_chain_safe \"$(dirname -- \"$path\")\" || return 1\n  [[ ! -L \"$path\" ]] || return 1\n  [[ ! -e \"$path\" || -f \"$path\" ]] || return 1\n}\n\nensure_directory() {\n  local dir=\"$1\" owner=\"$2\" group=\"$3\"\n  local current=\"/\" remaining=\"${dir#/}\" part\n  [[ \"$dir\" == /* ]] || return 1\n  while [[ -n \"$remaining\" ]]; do\n    part=\"${remaining%%/*}\"\n    if [[ \"$remaining\" == */* ]]; then\n      remaining=\"${remaining#*/}\"\n    else\n      remaining=''\n    fi\n    [[ -n \"$part\" && \"$part\" != \".\" && \"$part\" != \"..\" ]] || return 1\n    current=\"${current%/}/$part\"\n    [[ ! -L \"$current\" ]] || return 1\n    if [[ -e \"$current\" ]]; then\n      [[ -d \"$current\" ]] || return 1\n    else\n      mkdir -m 0750 -- \"$current\"\n      chown \"$owner:$group\" -- \"$current\"\n    fi\n  done\n}\n\nbackup_one() {\n  local source=\"$1\" name=\"$2\"\n  [[ ! -L \"$source\" ]] || die \"refusing symbolic link: $source\"\n  if [[ -e \"$source\" ]]; then\n    [[ -f \"$source\" ]] || die \"refusing non-regular file: $source\"\n    cp -- \"$source\" \"$ROLLBACK_DIR/$name\"\n    chmod 0600 \"$ROLLBACK_DIR/$name\"\n    : > \"$ROLLBACK_DIR/$name.present\"\n  fi\n}\n\nreplace_file() {\n  local source=\"$1\" destination=\"$2\" owner=\"$3\" group=\"$4\"\n  local temporary\n  temporary=\"$(mktemp \"${destination}.restore.XXXXXX\")\"\n  TEMP_FILES+=(\"$temporary\")\n  install -o \"$owner\" -g \"$group\" -m 0600 -- \"$source\" \"$temporary\"\n  mv -fT -- \"$temporary\" \"$destination\"\n}\n\nrestore_one() {\n  local name=\"$1\" destination=\"$2\" owner=\"$3\" group=\"$4\"\n  if [[ -f \"$ROLLBACK_DIR/$name.present\" ]]; then\n    [[ -f \"$ROLLBACK_DIR/$name\" && ! -L \"$ROLLBACK_DIR/$name\" ]] || return 1\n    replace_file \"$ROLLBACK_DIR/$name\" \"$destination\" \"$owner\" \"$group\"\n  else\n    rm -f -- \"$destination\"\n  fi\n}\n\nrestore_all() {\n  local failed=0\n  restore_one manager.db \"$MANAGER_DB\" \"$SERVICE_USER\" \"$SERVICE_GROUP\" || failed=1\n  restore_one manager-wal \"$MANAGER_DB-wal\" \"$SERVICE_USER\" \"$SERVICE_GROUP\" || failed=1\n  restore_one manager-shm \"$MANAGER_DB-shm\" \"$SERVICE_USER\" \"$SERVICE_GROUP\" || failed=1\n  restore_one user-bot.db \"$USER_BOT_DB\" \"$SERVICE_USER\" \"$SERVICE_GROUP\" || failed=1\n  restore_one user-bot-wal \"$USER_BOT_DB-wal\" \"$SERVICE_USER\" \"$SERVICE_GROUP\" || failed=1\n  restore_one user-bot-shm \"$USER_BOT_DB-shm\" \"$SERVICE_USER\" \"$SERVICE_GROUP\" || failed=1\n  restore_one user-bot.env \"$ENV_CONFIG_TARGET\" \"$SERVICE_USER\" \"$SERVICE_GROUP\" || failed=1\n  restore_one go.env \"$ENV_FILE\" root root || failed=1\n  return \"$failed\"\n}\n\ncleanup_temporaries() {\n  local temporary\n  for temporary in \"${TEMP_FILES[@]}\"; do\n    rm -f -- \"$temporary\"\n  done\n}\n\non_error() {\n  local status=\"${1:-1}\"\n  trap - ERR INT TERM\n  set +e\n  cleanup_temporaries\n  if [[ \"$STOP_ATTEMPTED\" -eq 1 ]]; then\n    if [[ \"$FILES_CHANGED\" -eq 1 && \"$BACKUP_COMPLETE\" -eq 1 ]]; then\n      printf 'Restore failed; rolling back original files...\\n' >&2\n      if restore_all; then\n        if systemctl daemon-reload && systemctl start \"$SERVICE\" && systemctl is-active --quiet \"$SERVICE\"; then\n          printf 'Original files restored and service started. Rollback files: %s\\n' \"$ROLLBACK_DIR\" >&2\n        else\n          systemctl stop \"$SERVICE\" >/dev/null 2>&1 || true\n          printf 'Original files restored, but the service could not be verified as started.\\n' >&2\n          printf 'Service left stopped. Rollback files: %s\\n' \"$ROLLBACK_DIR\" >&2\n        fi\n      else\n        systemctl stop \"$SERVICE\" >/dev/null 2>&1 || true\n        printf 'CRITICAL: automatic rollback was incomplete; service left stopped.\\n' >&2\n        printf 'Manual recovery files: %s\\n' \"$ROLLBACK_DIR\" >&2\n      fi\n    else\n      systemctl start \"$SERVICE\" >/dev/null 2>&1 || true\n      printf 'No live files were changed; the original service start was attempted.\\n' >&2\n      [[ -z \"$ROLLBACK_DIR\" ]] || printf 'Rollback workspace: %s\\n' \"$ROLLBACK_DIR\" >&2\n    fi\n  fi\n  exit \"$status\"\n}\n\ntrap 'on_error $?' ERR\ntrap 'on_error 130' INT\ntrap 'on_error 143' TERM\n\n[[ \"$EUID\" -eq 0 ]] || die 'run this script as root'\n[[ -d \"$STAGE\" && ! -L \"$STAGE\" ]] || die 'restore staging directory is missing or unsafe'\ndirectory_chain_safe \"$STAGE\" || die 'restore staging path contains a symlink or non-directory component'\nfor staged in \\\n  \"$STAGE/restore-manager.sqlite3\" \\\n  \"$STAGE/restore-user-bot.sqlite3\" \\\n  \"$STAGE/restore-user-bot.env\" \\\n  \"$STAGE/iranstock-watcher-go.env\"; do\n  [[ -f \"$staged\" && ! -L \"$staged\" ]] || die \"missing or unsafe staged file: $staged\"\ndone\n\nfor target in \"$MANAGER_DB\" \"$USER_BOT_DB\" \"$ENV_CONFIG_TARGET\" \"$ENV_FILE\"; do\n  target_path_safe \"$target\" || die \"unsafe destination path: $target\"\ndone\nfor sidecar in \"$MANAGER_DB-wal\" \"$MANAGER_DB-shm\" \"$USER_BOT_DB-wal\" \"$USER_BOT_DB-shm\"; do\n  [[ ! -L \"$sidecar\" ]] || die \"refusing symbolic link: $sidecar\"\n  [[ ! -e \"$sidecar\" || -f \"$sidecar\" ]] || die \"refusing non-regular file: $sidecar\"\ndone\n\nensure_directory \"$(dirname -- \"$MANAGER_DB\")\" \"$SERVICE_USER\" \"$SERVICE_GROUP\"\nensure_directory \"$(dirname -- \"$USER_BOT_DB\")\" \"$SERVICE_USER\" \"$SERVICE_GROUP\"\nensure_directory \"$(dirname -- \"$ENV_CONFIG_TARGET\")\" \"$SERVICE_USER\" \"$SERVICE_GROUP\"\nensure_directory \"$(dirname -- \"$ENV_FILE\")\" root root\n\nROLLBACK_BASE=\"$(dirname -- \"$MANAGER_DB\")\"\nSTAMP=\"$(date -u +%Y%m%dT%H%M%SZ)\"\nROLLBACK_DIR=\"$(mktemp -d \"$ROLLBACK_BASE/pre-restore-$STAMP.XXXXXX\")\"\nchmod 0700 \"$ROLLBACK_DIR\"\n\nSTOP_ATTEMPTED=1\nsystemctl stop \"$SERVICE\"\n\nbackup_one \"$MANAGER_DB\" manager.db\nbackup_one \"$MANAGER_DB-wal\" manager-wal\nbackup_one \"$MANAGER_DB-shm\" manager-shm\nbackup_one \"$USER_BOT_DB\" user-bot.db\nbackup_one \"$USER_BOT_DB-wal\" user-bot-wal\nbackup_one \"$USER_BOT_DB-shm\" user-bot-shm\nbackup_one \"$ENV_CONFIG_TARGET\" user-bot.env\nbackup_one \"$ENV_FILE\" go.env\nBACKUP_COMPLETE=1\n\n# From this point every failure invokes a full file-and-service rollback.\nFILES_CHANGED=1\nrm -f -- \"$MANAGER_DB-wal\" \"$MANAGER_DB-shm\" \"$USER_BOT_DB-wal\" \"$USER_BOT_DB-shm\"\nreplace_file \"$STAGE/restore-manager.sqlite3\" \"$MANAGER_DB\" \"$SERVICE_USER\" \"$SERVICE_GROUP\"\nreplace_file \"$STAGE/restore-user-bot.sqlite3\" \"$USER_BOT_DB\" \"$SERVICE_USER\" \"$SERVICE_GROUP\"\nreplace_file \"$STAGE/restore-user-bot.env\" \"$ENV_CONFIG_TARGET\" \"$SERVICE_USER\" \"$SERVICE_GROUP\"\nreplace_file \"$STAGE/iranstock-watcher-go.env\" \"$ENV_FILE\" root root\n\nsystemctl daemon-reload\nsystemctl start \"$SERVICE\"\nsystemctl is-active --quiet \"$SERVICE\"\n\ncleanup_temporaries\nprintf 'Restore applied and service is active. Previous files: %s\\n' \"$ROLLBACK_DIR\"\n"
	return strings.NewReplacer(
		"@@STAGE@@", shellQuote(result.StageDir),
		"@@MANAGER_DB@@", shellQuote(cfg.ManagerDBPath),
		"@@USER_BOT_DB@@", shellQuote(cfg.UserBotDBPath),
		"@@ENV_FILE@@", shellQuote(cfg.GoEnvFile),
		"@@CONFIG_TARGET@@", shellQuote(cfg.UserBotConfigPath),
		"@@SERVICE@@", shellQuote(cfg.ServiceName),
		"@@USER@@", shellQuote(cfg.ServiceUser),
		"@@GROUP@@", shellQuote(cfg.ServiceGroup),
	).Replace(script)
}

func prepareManagerDatabase(raw []byte, tempDir string) ([]byte, error) {
	path := filepath.Join(tempDir, "manager-source.sqlite3")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, fmt.Errorf("stage manager database: %w", err)
	}
	if err := validateSQLite(path, managerTables); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("UPDATE deliveries SET status='skipped', attempts=attempts+1, next_attempt=0, last_error='Pending delivery suppressed during cross-version restore.' WHERE status IN ('pending','sending')"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("suppress pending market deliveries: %w", err)
	}
	if hasTable(db, "alert_outbox") {
		if _, err := db.Exec("UPDATE alert_outbox SET status='skipped', attempts=attempts+1, next_attempt=0, last_error='Pending alert suppressed during cross-version restore.' WHERE status IN ('pending','sending')"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("suppress pending management alerts: %w", err)
		}
	}
	if _, err := db.Exec("INSERT INTO state(key,value) VALUES('monitor_enabled','false') ON CONFLICT(key) DO UPDATE SET value='false'"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("disable auto-resume monitor state: %w", err)
	}
	if _, err := db.Exec("INSERT INTO state(key,value) VALUES('alerts_user_bot_expected_running','false') ON CONFLICT(key) DO UPDATE SET value='false'"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("disable restored user-bot running expectation: %w", err)
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("finalize restored manager database: %w", err)
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func prepareUserBotDatabase(raw []byte, tempDir string) ([]byte, error) {
	path := filepath.Join(tempDir, "user-bot-source.sqlite3")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, fmt.Errorf("stage Python user-bot database: %w", err)
	}
	if err := validateSQLite(path, userBotTables); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("UPDATE user_bot_deliveries SET status='skipped', attempts=attempts+1, next_attempt=0, last_error='Pending delivery suppressed during cross-version restore.' WHERE status='pending'"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("suppress pending Python user-bot deliveries: %w", err)
	}
	if _, err := db.Exec("UPDATE user_bot_users SET access_state='pending'"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("require membership revalidation after restore: %w", err)
	}
	for _, table := range []string{"user_bot_memberships", "user_bot_symbol_candidates", "user_bot_user_state"} {
		if hasTable(db, table) {
			if _, err := db.Exec("DELETE FROM " + table); err != nil {
				_ = db.Close()
				return nil, fmt.Errorf("clear stale Python user-bot state: %w", err)
			}
		}
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func snapshotOrCreateUserBotDB(ctx context.Context, path, tempDir string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		data, createErr := createEmptyUserBotDB(filepath.Join(tempDir, "empty-user-bot.sqlite3"))
		return data, false, createErr
	}
	if err != nil {
		return nil, false, fmt.Errorf("inspect Python user-bot database: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, backupError("دیتابیس همراه ربات کاربران نباید پیوند نمادین یا فایل ویژه باشد.")
	}
	data, err := storage.SnapshotSQLiteFile(ctx, path, tempDir)
	if err != nil {
		return nil, false, fmt.Errorf("snapshot Python user-bot database: %w", err)
	}
	if err := validateSQLiteBytes(data, userBotTables, tempDir); err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func sanitizeManagerDatabase(raw []byte, tempDir string) ([]byte, error) {
	return prepareManagerDatabase(raw, tempDir)
}

func sanitizeUserBotDatabase(raw []byte, tempDir string) ([]byte, int, error) {
	path := filepath.Join(tempDir, "user-bot-to-export.sqlite3")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, 0, err
	}
	if err := validateSQLite(path, userBotTables); err != nil {
		return nil, 0, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, 0, err
	}
	var users int
	if err := db.QueryRow("SELECT COUNT(*) FROM user_bot_users").Scan(&users); err != nil {
		_ = db.Close()
		return nil, 0, err
	}
	if _, err := db.Exec("UPDATE user_bot_deliveries SET status='skipped', attempts=attempts+1, next_attempt=0, last_error='Pending delivery suppressed during cross-version restore.' WHERE status IN ('pending','sending')"); err != nil {
		_ = db.Close()
		return nil, 0, err
	}
	if _, err := db.Exec("UPDATE user_bot_users SET access_state='pending'"); err != nil {
		_ = db.Close()
		return nil, 0, err
	}
	for _, table := range []string{"user_bot_memberships", "user_bot_symbol_candidates", "user_bot_user_state"} {
		if hasTable(db, table) {
			if _, err := db.Exec("DELETE FROM " + table); err != nil {
				_ = db.Close()
				return nil, 0, err
			}
		}
	}
	if _, err := db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		_ = db.Close()
		return nil, 0, err
	}
	if err := db.Close(); err != nil {
		return nil, 0, err
	}
	data, err := os.ReadFile(path)
	return data, users, err
}

func validateSQLiteBytes(data []byte, required []string, tempDir string) error {
	path := filepath.Join(tempDir, "validate-userbot.sqlite3")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return validateSQLite(path, required)
}

var requiredColumns = map[string][]string{
	"settings":                   {"key", "value"},
	"watchlist":                  {"ins_code", "symbol", "name", "flow", "added_at"},
	"state":                      {"key", "value"},
	"messages":                   {"id", "source", "external_id", "symbol", "title", "body", "published_at", "url", "created_at"},
	"deliveries":                 {"id", "message_id", "destination", "status", "attempts", "next_attempt", "last_error", "sent_at"},
	"alert_outbox":               {"id", "created_at", "event_key", "severity", "title", "detail", "status", "attempts", "next_attempt", "sent_at", "last_error"},
	"user_bot_users":             {"telegram_user_id", "chat_id", "username", "first_name", "access_state", "created_at", "last_seen_at"},
	"user_bot_memberships":       {"telegram_user_id", "channel_id", "member_status", "is_member", "checked_at", "valid_until"},
	"user_bot_symbols":           {"telegram_user_id", "ins_code", "symbol", "name", "flow", "added_at"},
	"user_bot_symbol_candidates": {"telegram_user_id", "ins_code", "symbol", "name", "flow", "expires_at"},
	"user_bot_user_state":        {"telegram_user_id", "key", "value", "updated_at"},
	"user_bot_updates":           {"update_id", "processed_at"},
	"user_bot_state":             {"key", "value"},
	"user_bot_messages":          {"id", "source", "external_id", "ins_code", "symbol", "title", "body", "published_at", "url", "created_at"},
	"user_bot_deliveries":        {"id", "message_id", "telegram_user_id", "status", "attempts", "next_attempt", "last_error", "sent_at"},
	"user_bot_logs":              {"id", "timestamp", "level", "component", "event", "result", "correlation_id", "user_ref_masked", "details_json"},
}

func validateSQLite(path string, required []string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return backupError("دیتابیس داخل بک‌آپ SQLite معتبر نیست.")
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return backupError("سلامت دیتابیس داخل بک‌آپ تأیید نشد.")
	}
	for _, table := range required {
		if !hasTable(db, table) {
			return backupError("ساختار دیتابیس داخل بک‌آپ ناقص است: " + table)
		}
		columns, ok := requiredColumns[table]
		if !ok {
			return backupError("تعریف schema برای جدول " + table + " موجود نیست.")
		}
		rows, err := db.Query("PRAGMA table_info(" + table + ")")
		if err != nil {
			return backupError("خواندن ستون‌های جدول " + table + " ناموفق بود.")
		}
		found := make(map[string]bool)
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				_ = rows.Close()
				return backupError("خواندن schema جدول " + table + " ناموفق بود.")
			}
			found[name] = true
		}
		rowErr := rows.Err()
		_ = rows.Close()
		if rowErr != nil {
			return backupError("خواندن schema جدول " + table + " ناموفق بود.")
		}
		for _, column := range columns {
			if !found[column] {
				return backupError("ستون " + column + " در جدول " + table + " وجود ندارد؛ schema این بک‌آپ برای بازیابی سازگار نیست.")
			}
		}
	}
	if hasTable(db, "alert_outbox") {
		for _, column := range requiredColumns["alert_outbox"] {
			if !hasColumn(db, "alert_outbox", column) {
				return backupError("ستون " + column + " در جدول alert_outbox وجود ندارد.")
			}
		}
	}
	return nil
}

func hasColumn(db *sql.DB, table, column string) bool {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey) == nil && name == column {
			return true
		}
	}
	return false
}

func hasTable(db *sql.DB, table string) bool {
	var name string
	err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name)
	return err == nil && name == table
}

func readOptionalRegularFile(path string, maxSize int64) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, errors.New("file must be a regular file, not a symlink")
	}
	if info.Size() > maxSize {
		return nil, false, errors.New("file exceeds the allowed size")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	if !utf8.Valid(data) {
		return nil, false, errors.New("file is not valid UTF-8")
	}
	return data, true, nil
}
