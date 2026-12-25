package userbot

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	userBotTokenPattern       = regexp.MustCompile("^[0-9]{5,}:[A-Za-z0-9_-]{6,}$")
	userBotChannelPattern     = regexp.MustCompile("^(?:-100[0-9]{5,}|@[A-Za-z0-9_]{5,32})$")
	userBotNamePattern        = regexp.MustCompile("^/[A-Za-z0-9_]{5,32}$")
	userBotInviteTokenPattern = regexp.MustCompile("^[A-Za-z0-9_-]{10,}$")
)

type Config struct {
	Token               string
	RequiredChannel     string
	JoinURL             string
	DatabasePath        string
	TSETMCInterval      int
	TSETMCStateInterval int
	CodalInterval       int
	LogLevel            string
}

type ConfigInput struct {
	Token               string
	RequiredChannel     string
	JoinURL             string
	TSETMCInterval      string
	TSETMCStateInterval string
	CodalInterval       string
	ClearToken          bool
}

type PublicConfig struct {
	TokenConfigured     bool
	TokenMasked         string
	RequiredChannel     string
	JoinURL             string
	TSETMCInterval      int
	TSETMCStateInterval int
	CodalInterval       int
	Ready               bool
}

func DefaultConfig() Config {
	return Config{TSETMCInterval: 45, TSETMCStateInterval: 60, CodalInterval: 180, LogLevel: "INFO"}
}

func ReadConfig(path string) (Config, error) {
	config := DefaultConfig()
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("inspect user-bot configuration: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return Config{}, errors.New("فایل تنظیمات ربات نباید پیوند نمادین باشد.")
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return Config{}, errors.New("مجوزهای فایل تنظیمات ربات امن نیست.")
		}
	}
	if info.Size() > 16<<10 {
		return Config{}, errors.New("فایل تنظیمات ربات بیش از اندازه مجاز است.")
	}
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open user-bot configuration: %w", err)
	}
	defer file.Close()

	values := map[string]string{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 16<<10)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			return Config{}, errors.New("فایل تنظیمات ربات ساختار معتبری ندارد.")
		}
		key = strings.TrimSpace(key)
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') ||
			(value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		if value != strings.TrimSpace(value) {
			return Config{}, errors.New("مقدار نامعتبر در فایل تنظیمات ربات وجود دارد.")
		}
		switch key {
		case "USER_BOT_TOKEN", "USER_BOT_REQUIRED_CHANNEL", "USER_BOT_JOIN_URL",
			"USER_BOT_TSETMC_INTERVAL", "USER_BOT_TSETMC_STATE_INTERVAL",
			"USER_BOT_CODAL_INTERVAL", "USER_BOT_DB_PATH", "USER_BOT_LOG_LEVEL",
			"USER_BOT_TELEGRAM_PROXY_B64":
		default:
			return Config{}, errors.New("ساختار فایل تنظیمات ربات معتبر نیست.")
		}
		if _, exists := values[key]; exists {
			return Config{}, errors.New("کلید تکراری در فایل تنظیمات ربات وجود دارد.")
		}
		if strings.ContainsAny(value, "\r\n\x00\"'\\") {
			return Config{}, errors.New("مقدار نامعتبر در فایل تنظیمات ربات وجود دارد.")
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return Config{}, fmt.Errorf("read user-bot configuration: %w", err)
	}

	config.Token = values["USER_BOT_TOKEN"]
	config.RequiredChannel = values["USER_BOT_REQUIRED_CHANNEL"]
	config.JoinURL = values["USER_BOT_JOIN_URL"]
	config.DatabasePath = values["USER_BOT_DB_PATH"]
	if value, ok := values["USER_BOT_TSETMC_INTERVAL"]; ok {
		config.TSETMCInterval, err = strconv.Atoi(value)
		if err != nil {
			return Config{}, errors.New("فاصله بررسی TSETMC باید عدد صحیح باشد.")
		}
	}
	if value, ok := values["USER_BOT_TSETMC_STATE_INTERVAL"]; ok {
		config.TSETMCStateInterval, err = strconv.Atoi(value)
		if err != nil {
			return Config{}, errors.New("فاصله بررسی تغییر وضعیت نماد باید عدد صحیح باشد.")
		}
	}
	if value, ok := values["USER_BOT_CODAL_INTERVAL"]; ok {
		config.CodalInterval, err = strconv.Atoi(value)
		if err != nil {
			return Config{}, errors.New("فاصله بررسی کدال باید عدد صحیح باشد.")
		}
	}
	if value, ok := values["USER_BOT_LOG_LEVEL"]; ok {
		config.LogLevel = strings.ToUpper(value)
	}
	if err := validateConfig(config, false); err != nil {
		return Config{}, err
	}
	if config.DatabasePath != "" && (!filepath.IsAbs(config.DatabasePath) ||
		filepath.Clean(config.DatabasePath) != config.DatabasePath ||
		strings.ContainsAny(config.DatabasePath, " =\t\r\n\x00\"'\\") ||
		strings.Contains(config.DatabasePath, "..")) {
		return Config{}, errors.New("مسیر دیتابیس مستقل ربات معتبر نیست.")
	}
	return config, nil
}

func SaveConfig(path string, input ConfigInput) (Config, error) {
	previous, err := ReadConfig(path)
	if err != nil {
		return Config{}, err
	}
	token := strings.TrimSpace(input.Token)
	if input.ClearToken {
		token = ""
	} else if token == "" {
		token = previous.Token
	}
	tsetmcInterval, err := parseInterval(input.TSETMCInterval, 45, 20, 600, "TSETMC")
	if err != nil {
		return Config{}, err
	}
	stateInterval, err := parseInterval(input.TSETMCStateInterval, 60, 20, 600, "تغییر وضعیت نماد")
	if err != nil {
		return Config{}, err
	}
	codalInterval, err := parseInterval(input.CodalInterval, 180, 120, 3600, "کدال")
	if err != nil {
		return Config{}, err
	}
	config := Config{
		Token: token, RequiredChannel: strings.TrimSpace(input.RequiredChannel),
		JoinURL: strings.TrimSpace(input.JoinURL), DatabasePath: previous.DatabasePath,
		TSETMCInterval: tsetmcInterval, TSETMCStateInterval: stateInterval,
		CodalInterval: codalInterval, LogLevel: previous.LogLevel,
	}
	if config.RequiredChannel == "" || config.JoinURL == "" {
		return Config{}, errors.New("شناسه کانال و لینک عضویت الزامی هستند.")
	}
	if err := validateConfig(config, false); err != nil {
		return Config{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return Config{}, fmt.Errorf("create user-bot configuration directory: %w", err)
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return Config{}, errors.New("فایل تنظیمات ربات نباید پیوند نمادین باشد.")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("inspect user-bot configuration destination: %w", err)
	}
	lines := []string{
		"USER_BOT_REQUIRED_CHANNEL=" + config.RequiredChannel,
		"USER_BOT_JOIN_URL=" + config.JoinURL,
		"USER_BOT_TSETMC_INTERVAL=" + strconv.Itoa(config.TSETMCInterval),
		"USER_BOT_TSETMC_STATE_INTERVAL=" + strconv.Itoa(config.TSETMCStateInterval),
		"USER_BOT_CODAL_INTERVAL=" + strconv.Itoa(config.CodalInterval),
		"USER_BOT_LOG_LEVEL=" + config.LogLevel,
	}
	if config.Token != "" {
		lines = append([]string{"USER_BOT_TOKEN=" + config.Token}, lines...)
	}
	if config.DatabasePath != "" {
		lines = append(lines, "USER_BOT_DB_PATH="+config.DatabasePath)
	}
	payload := strings.Join(lines, "\n") + "\n"
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return Config{}, fmt.Errorf("create temporary user-bot configuration: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return Config{}, fmt.Errorf("protect temporary user-bot configuration: %w", err)
	}
	if _, err := temp.WriteString(payload); err != nil {
		_ = temp.Close()
		return Config{}, fmt.Errorf("write user-bot configuration: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return Config{}, fmt.Errorf("sync user-bot configuration: %w", err)
	}
	if err := temp.Close(); err != nil {
		return Config{}, fmt.Errorf("close user-bot configuration: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		return Config{}, fmt.Errorf("replace user-bot configuration: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return Config{}, fmt.Errorf("set user-bot configuration permissions: %w", err)
	}
	if directory, err := os.Open(filepath.Dir(path)); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return config, nil
}

func PublicConfiguration(config Config) PublicConfig {
	masked := ""
	if len(config.Token) > 7 {
		masked = config.Token[:3] + "••••••" + config.Token[len(config.Token)-4:]
	}
	return PublicConfig{
		TokenConfigured: config.Token != "", TokenMasked: masked,
		RequiredChannel: config.RequiredChannel, JoinURL: config.JoinURL,
		TSETMCInterval: config.TSETMCInterval, TSETMCStateInterval: config.TSETMCStateInterval,
		CodalInterval: config.CodalInterval,
		Ready:         config.Token != "" && config.RequiredChannel != "" && config.JoinURL != "",
	}
}

func validateConfig(config Config, requireReady bool) error {
	if config.Token != "" && !userBotTokenPattern.MatchString(config.Token) {
		return errors.New("قالب توکن ربات معتبر نیست.")
	}
	if config.RequiredChannel != "" && !userBotChannelPattern.MatchString(config.RequiredChannel) {
		return errors.New("شناسه کانال باید به‌شکل @username یا شناسه عددی -100... باشد.")
	}
	if config.JoinURL != "" {
		parsed, err := url.Parse(config.JoinURL)
		path := ""
		if err == nil {
			path = parsed.EscapedPath()
		}
		validPath := userBotNamePattern.MatchString(path)
		if strings.HasPrefix(path, "/+") {
			validPath = userBotInviteTokenPattern.MatchString(strings.TrimPrefix(path, "/+"))
		}
		if strings.HasPrefix(path, "/joinchat/") {
			validPath = userBotInviteTokenPattern.MatchString(strings.TrimPrefix(path, "/joinchat/"))
		}
		if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), "t.me") ||
			parsed.User != nil || parsed.Port() != "" || parsed.RawQuery != "" || parsed.Fragment != "" ||
			!validPath {
			return errors.New("لینک عضویت باید یک پیوند معتبر و مستقیم HTTPS از دامنه t.me باشد.")
		}
	}
	if config.TSETMCInterval < 20 || config.TSETMCInterval > 600 ||
		config.TSETMCStateInterval < 20 || config.TSETMCStateInterval > 600 ||
		config.CodalInterval < 120 || config.CodalInterval > 3600 {
		return errors.New("فواصل بررسی ربات کاربران خارج از بازه مجاز هستند.")
	}
	switch strings.ToUpper(config.LogLevel) {
	case "DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL":
	default:
		return errors.New("سطح لاگ ربات معتبر نیست.")
	}
	if requireReady && (config.Token == "" || config.RequiredChannel == "" || config.JoinURL == "") {
		return errors.New("ابتدا توکن، کانال اجباری و لینک عضویت را کامل کن.")
	}
	return nil
}

func parseInterval(raw string, fallback, minimum, maximum int, field string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minimum || value > maximum {
		return 0, fmt.Errorf("فاصله %s باید بین %d و %d ثانیه باشد.", field, minimum, maximum)
	}
	return value, nil
}

func hasParentPathSegment(path string) bool {
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == ".." {
			return true
		}
	}
	return false
}
