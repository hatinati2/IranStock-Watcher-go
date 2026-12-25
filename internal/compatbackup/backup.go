package compatbackup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	_ "modernc.org/sqlite"
)

const (
	Format              = "iranstock-full-instance"
	Version             = 1
	MaxBackupBytes      = 256 << 20
	maxArchiveFiles     = 8
	ManagerDBMember     = "databases/manager.sqlite3"
	UserBotDBMember     = "databases/user-bot.sqlite3"
	UserBotConfigMember = "configuration/user-bot.env"
	PanelEnvMember      = "system/panel-environment.json"
	ManifestMember      = "manifest.json"
)

var (
	panelPathPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	adminUserPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,48}$`)
	safeStageID      = regexp.MustCompile(`^restore-[A-Za-z0-9_-]{6,64}$`)
)

var managerTables = []string{"settings", "watchlist", "state", "messages", "deliveries"}
var userBotTables = []string{
	"user_bot_users", "user_bot_memberships", "user_bot_symbols",
	"user_bot_symbol_candidates", "user_bot_user_state", "user_bot_updates",
	"user_bot_state", "user_bot_messages", "user_bot_deliveries", "user_bot_logs",
}

type Error struct{ Message string }

func (e *Error) Error() string {
	return e.Message
}

func backupError(message string) error {
	return &Error{Message: message}
}

type Config struct {
	ManagerDBPath     string
	DataDir           string
	UserBotDBPath     string
	UserBotConfigPath string
	GoEnvFile         string
	RestoreRoot       string
	CurrentEnv        map[string]string
	ServiceName       string
	ServiceUser       string
	ServiceGroup      string
	AppVersion        string
}

type Manifest struct {
	Format     string                `json:"format"`
	Version    int                   `json:"version"`
	CreatedAt  string                `json:"created_at"`
	AppVersion string                `json:"app_version"`
	Contains   map[string]bool       `json:"contains"`
	Files      map[string]FileDigest `json:"files"`
}

type FileDigest struct {
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

type RestoreResult struct {
	StageID                string
	StageDir               string
	ManagerDBStagePath     string
	UserBotDBStagePath     string
	UserBotConfigStagePath string
	GoEnvStagePath         string
	ApplyScriptPath        string
	CreatedAt              string
	AppVersion             string
	HasUserBotConfig       bool
}

type archiveContents struct {
	files    map[string][]byte
	manifest Manifest
}

func ConfigFromEnvironment(managerDBPath string) Config {
	env := make(map[string]string)
	for _, key := range []string{
		"HTTP_ADDR", "PANEL_PATH", "ADMIN_USER", "ADMIN_PASSWORD_HASH",
		"SESSION_SECRET", "DATA_DIR", "DB_PATH", "TZ",
		"USER_BOT_COMPAT_DB_PATH", "USER_BOT_COMPAT_CONFIG_PATH",
		"GO_ENV_FILE", "APP_VERSION",
	} {
		env[key] = os.Getenv(key)
	}
	dataDir := strings.TrimSpace(env["DATA_DIR"])
	if dataDir == "" {
		dataDir = filepath.Dir(managerDBPath)
	}
	userBotDBPath := strings.TrimSpace(env["USER_BOT_COMPAT_DB_PATH"])
	if userBotDBPath == "" {
		userBotDBPath = filepath.Join(dataDir, "user-bot.sqlite3")
	}
	userBotConfigPath := strings.TrimSpace(env["USER_BOT_COMPAT_CONFIG_PATH"])
	if userBotConfigPath == "" {
		userBotConfigPath = filepath.Join(dataDir, "user-bot.env")
	}
	goEnvFile := strings.TrimSpace(env["GO_ENV_FILE"])
	if goEnvFile == "" {
		goEnvFile = "/etc/default/iranstock-watcher-go"
	}
	return Config{
		ManagerDBPath: managerDBPath, DataDir: dataDir,
		UserBotDBPath: userBotDBPath, UserBotConfigPath: userBotConfigPath,
		GoEnvFile: goEnvFile, RestoreRoot: filepath.Join(dataDir, "restore-staging"),
		CurrentEnv: env, ServiceName: "iranstock-watcher-go",
		ServiceUser: "iranstock-go", ServiceGroup: "iranstock-go",
		AppVersion: env["APP_VERSION"],
	}
}

// CreatePythonCompatibleBackup produces the ZIP layout accepted by Python full_backup.py.
// The dormant Python user-bot database and its optional configuration are preserved.
func CreatePythonCompatibleBackup(ctx context.Context, store *storage.Store, cfg Config) ([]byte, error) {
	if store == nil {
		return nil, backupError("پایگاه دادهٔ پنل Go آماده نیست.")
	}
	if err := cfg.validatePaths(); err != nil {
		return nil, err
	}
	tempDir, err := os.MkdirTemp("", "iranstock-cross-backup-*")
	if err != nil {
		return nil, fmt.Errorf("create backup workspace: %w", err)
	}
	defer os.RemoveAll(tempDir)

	managerData, err := store.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshot manager database: %w", err)
	}
	managerData, err = sanitizeManagerDatabase(managerData, tempDir)
	if err != nil {
		return nil, err
	}
	userBotData, _, err := snapshotOrCreateUserBotDB(ctx, cfg.UserBotDBPath, tempDir)
	if err != nil {
		return nil, err
	}
	userBotData, _, err := sanitizeUserBotDatabase(userBotData, tempDir)
	if err != nil {
		return nil, err
	}

	members := map[string][]byte{
		ManagerDBMember: managerData,
		UserBotDBMember: userBotData,
	}
	configBytes, configExists, err := readOptionalRegularFile(cfg.UserBotConfigPath, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("read Python user-bot configuration: %w", err)
	}
	if configExists {
		configBytes, err = repointUserBotConfig(configBytes, cfg.UserBotDBPath)
		if err != nil {
			return nil, fmt.Errorf("normalize Python user-bot configuration: %w", err)
		}
		members[UserBotConfigMember] = configBytes
	}
	panelEnv, err := buildPythonPanelEnvironment(cfg)
	if err != nil {
		return nil, err
	}
	envBytes, err := json.MarshalIndent(panelEnv, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode Python-compatible environment: %w", err)
	}
	members[PanelEnvMember] = append(envBytes, '\n')

	var uncompressedTotal int64
	for _, data := range members {
		uncompressedTotal += int64(len(data))
		if uncompressedTotal > MaxBackupBytes {
			return nil, backupError("حجم بازشدهٔ اجزای بک‌آپ از سقف ۲۵۶ مگابایت بیشتر است.")
		}
	}
	manifest := Manifest{
		Format: Format, Version: Version,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
		AppVersion: truncate(cfg.AppVersion, 128),
		Contains: map[string]bool{
			"manager_database":                 true,
			"user_bot_database":                true,
			"manager_environment":              true,
			"user_bot_credentials_and_channel": configExists,
		},
		Files: make(map[string]FileDigest, len(members)),
	}
	for name, data := range members {
		sum := sha256.Sum256(data)
		manifest.Files[name] = FileDigest{Size: len(data), SHA256: hex.EncodeToString(sum[:])}
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode backup manifest: %w", err)
	}
	members[ManifestMember] = append(manifestBytes, '\n')

	var output bytes.Buffer
	zw := zip.NewWriter(&output)
	for _, name := range []string{
		ManagerDBMember, UserBotDBMember, UserBotConfigMember, PanelEnvMember, ManifestMember,
	} {
		data, exists := members[name]
		if !exists {
			continue
		}
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o600)
		header.SetModTime(time.Now())
		writer, err := zw.CreateHeader(header)
		if err != nil {
			_ = zw.Close()
			return nil, fmt.Errorf("create backup ZIP member: %w", err)
		}
		if _, err := writer.Write(data); err != nil {
			_ = zw.Close()
			return nil, fmt.Errorf("write backup ZIP member: %w", err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("finalize backup ZIP: %w", err)
	}
	if output.Len() > MaxBackupBytes {
		return nil, backupError("حجم بک‌آپ از سقف ۲۵۶ مگابایت بیشتر است.")
	}
	return output.Bytes(), nil
}

func ValidatePythonCompatibleBackup(raw []byte) (Manifest, error) {
	contents, err := readArchive(raw)
	if err != nil {
		return Manifest{}, err
	}
	return contents.manifest, nil
}

func (cfg Config) validatePaths() error {
	paths := map[string]string{
		"manager database":              cfg.ManagerDBPath,
		"data directory":                cfg.DataDir,
		"Python user-bot database":      cfg.UserBotDBPath,
		"Python user-bot configuration": cfg.UserBotConfigPath,
		"Go environment file":           cfg.GoEnvFile,
		"restore root":                  cfg.RestoreRoot,
	}
	for name, path := range paths {
		if strings.TrimSpace(path) == "" || !filepath.IsAbs(path) || hasControlChars(path) || len(path) > 4096 {
			return backupError("مسیر " + name + " باید مطلق، غیرخالی و بدون نویسهٔ کنترلی باشد.")
		}
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return backupError("مسیر " + name + " نباید پیوند نمادین باشد.")
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return backupError("بررسی مسیر " + name + " ناموفق بود.")
		}
	}
	if cfg.ServiceName == "" {
		return backupError("نام سرویس برای اسکریپت بازیابی مشخص نیست.")
	}
	return nil
}

func buildPythonPanelEnvironment(cfg Config) (map[string]string, error) {
	env := cfg.CurrentEnv
	adminUser := strings.TrimSpace(env["ADMIN_USER"])
	passwordHash := strings.TrimSpace(env["ADMIN_PASSWORD_HASH"])
	sessionSecret := strings.TrimSpace(env["SESSION_SECRET"])
	if !adminUserPattern.MatchString(adminUser) || passwordHash == "" || sessionSecret == "" {
		return nil, backupError("اطلاعات ورود مدیر Go برای ساخت بک‌آپ سازگار با Python کامل نیست.")
	}
	addr := strings.TrimSpace(env["HTTP_ADDR"])
	if addr == "" {
		addr = "0.0.0.0:8080"
	}
	_, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, backupError("HTTP_ADDR معتبر نیست و شماره پورت پنل قابل استخراج نیست.")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, backupError("پورت پنل Go معتبر نیست.")
	}
	panelPath := strings.Trim(strings.TrimSpace(env["PANEL_PATH"]), "/")
	if !panelPathPattern.MatchString(panelPath) {
		return nil, backupError("مسیر پنل Go برای قالب Python معتبر نیست؛ مسیر باید یک بخش ۸ تا ۱۲۸ نویسه‌ای از حروف، ارقام، خط تیره و زیرخط باشد.")
	}
	dataDir, _ := filepath.Abs(cfg.DataDir)
	managerPath, _ := filepath.Abs(cfg.ManagerDBPath)
	userBotPath, _ := filepath.Abs(cfg.UserBotDBPath)
	tz := strings.TrimSpace(env["TZ"])
	if tz == "" {
		tz = "Asia/Tehran"
	}
	values := map[string]string{
		"APP_PORT": strconv.Itoa(port), "PANEL_PATH": panelPath,
		"ADMIN_USER": adminUser, "ADMIN_PASSWORD_HASH": passwordHash,
		"SESSION_SECRET": sessionSecret, "DATA_DIR": dataDir,
		"DB_PATH": managerPath, "TZ": tz, "USER_BOT_DB_PATH": userBotPath,
	}
	for key, value := range values {
		if len(value) > 4096 || hasControlChars(value) {
			return nil, backupError("مقدار " + key + " برای قالب بک‌آپ قابل ذخیره‌سازی امن نیست.")
		}
	}
	return values, nil
}

func readArchive(raw []byte) (archiveContents, error) {
	if len(raw) < 4 || len(raw) > MaxBackupBytes {
		return archiveContents{}, backupError("حجم یا ساختار ZIP بک‌آپ نامعتبر است.")
	}
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return archiveContents{}, backupError("فایل بک‌آپ ZIP معتبر نیست.")
	}
	if len(reader.File) > maxArchiveFiles {
		return archiveContents{}, backupError("تعداد اجزای داخل فایل بک‌آپ غیرمجاز است.")
	}
	allowed := map[string]bool{
		ManifestMember: true, ManagerDBMember: true, UserBotDBMember: true,
		UserBotConfigMember: true, PanelEnvMember: true,
	}
	files := make(map[string][]byte, len(reader.File))
	total := int64(0)
	for _, entry := range reader.File {
		if !allowed[entry.Name] || entry.FileInfo().IsDir() {
			return archiveContents{}, backupError("فایل ناشناخته یا مسیر غیرمجاز در ZIP بک‌آپ وجود دارد.")
		}
		if _, exists := files[entry.Name]; exists {
			return archiveContents{}, backupError("نام تکراری در فایل بک‌آپ وجود دارد.")
		}
		mode := entry.Mode()
		if mode&os.ModeSymlink != 0 || (mode.Type() != 0 && !mode.IsRegular()) {
			return archiveContents{}, backupError("فایل بک‌آپ نباید شامل پیوند نمادین یا فایل ویژه باشد.")
		}
		if entry.UncompressedSize64 > uint64(MaxBackupBytes) {
			return archiveContents{}, backupError("یکی از اجزای بک‌آپ بیش از حد بزرگ است.")
		}
		total += int64(entry.UncompressedSize64)
		if total > MaxBackupBytes {
			return archiveContents{}, backupError("حجم بازشدهٔ بک‌آپ از سقف ۲۵۶ مگابایت بیشتر است.")
		}
		file, err := entry.Open()
		if err != nil {
			return archiveContents{}, backupError("بازکردن یکی از اجزای ZIP بک‌آپ ناموفق بود.")
		}
		data, readErr := io.ReadAll(io.LimitReader(file, MaxBackupBytes+1))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil || len(data) > MaxBackupBytes ||
			uint64(len(data)) != entry.UncompressedSize64 {
			return archiveContents{}, backupError("خواندن یا اندازهٔ یکی از اجزای ZIP بک‌آپ نامعتبر است.")
		}
		files[entry.Name] = data
	}
	for _, required := range []string{ManifestMember, ManagerDBMember, UserBotDBMember, PanelEnvMember} {
		if _, ok := files[required]; !ok {
			return archiveContents{}, backupError("بک‌آپ کامل Python/Go ناقص است و جزء ضروری " + required + " را ندارد.")
		}
	}
	var manifest Manifest
	if err := json.Unmarshal(files[ManifestMember], &manifest); err != nil {
		return archiveContents{}, backupError("manifest داخل بک‌آپ قابل خواندن نیست.")
	}
	if manifest.Format != Format || manifest.Version != Version || manifest.Files == nil {
		return archiveContents{}, backupError("قالب یا نسخهٔ بک‌آپ با فرمت iranstock-full-instance پشتیبانی نمی‌شود.")
	}
	if len(manifest.Files) != len(files)-1 {
		return archiveContents{}, backupError("فهرست manifest با اجزای واقعی بک‌آپ مطابقت ندارد.")
	}
	for name, data := range files {
		if name == ManifestMember {
			continue
		}
		digest, exists := manifest.Files[name]
		if !exists || digest.Size != len(data) {
			return archiveContents{}, backupError("اندازهٔ جزء " + name + " با manifest مطابقت ندارد.")
		}
		sum := sha256.Sum256(data)
		expected, err := hex.DecodeString(digest.SHA256)
		if err != nil || len(expected) != sha256.Size ||
			subtle.ConstantTimeCompare(sum[:], expected) != 1 {
			return archiveContents{}, backupError("checksum جزء " + name + " نامعتبر است.")
		}
	}
	return archiveContents{files: files, manifest: manifest}, nil
}

func systemdQuote(value string) string {
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(value) + "\""
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", " '\\''") + "'"
}

func hasControlChars(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}

func writeExclusive(path string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("create staged restore file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("write staged restore file: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("sync staged restore file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close staged restore file: %w", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("protect staged restore file: %w", err)
	}
	return nil
}
