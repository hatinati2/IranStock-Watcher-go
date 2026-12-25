package userbot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testUserBotToken = "123456:abcdefGHIJKLMNOPQRSTUVWXYZ_123456"

func TestSaveConfigPreservesTokenAndUsesOwnerOnlyPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user-bot.env")
	config, err := SaveConfig(path, ConfigInput{
		Token: testUserBotToken, RequiredChannel: "@market_channel",
		JoinURL: "https://t.me/market_channel",
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.Token != testUserBotToken || config.TSETMCInterval != 45 ||
		config.TSETMCStateInterval != 60 || config.CodalInterval != 180 {
		t.Fatalf("unexpected saved configuration: %#v", config)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(mustReadFile(t, path), "USER_BOT_LOG_LEVEL=INFO",
		"USER_BOT_LOG_LEVEL=DEBUG\nUSER_BOT_TELEGRAM_PROXY_B64=c29tZXByb3h5", 1)
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("configuration mode = %o, want 600", info.Mode().Perm())
	}

	config, err = SaveConfig(path, ConfigInput{
		RequiredChannel: "-1001234567890", JoinURL: "https://t.me/+InviteToken_123456",
		TSETMCInterval: "80", TSETMCStateInterval: "90", CodalInterval: "240",
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.Token != testUserBotToken || config.TSETMCInterval != 80 || config.LogLevel != "DEBUG" {
		t.Fatalf("blank token/log level did not preserve previous values: %#v", config)
	}
	if strings.Contains(mustReadFile(t, path), "USER_BOT_TELEGRAM_PROXY_B64") {
		t.Fatal("proxy-only configuration was retained by the Go writer")
	}
	read, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if read.Token != testUserBotToken || read.RequiredChannel != "-1001234567890" {
		t.Fatalf("unexpected read configuration: %#v", read)
	}
}

func TestSaveConfigRequiresExplicitTokenClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user-bot.env")
	_, err := SaveConfig(path, ConfigInput{
		Token: testUserBotToken, RequiredChannel: "@market_channel", JoinURL: "https://t.me/market_channel",
	})
	if err != nil {
		t.Fatal(err)
	}
	config, err := SaveConfig(path, ConfigInput{
		RequiredChannel: "@market_channel", JoinURL: "https://t.me/market_channel", ClearToken: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.Token != "" {
		t.Fatal("explicit token clear did not clear the stored token")
	}
	if strings.Contains(mustReadFile(t, path), testUserBotToken) {
		t.Fatal("cleared token remains in configuration")
	}
}

func TestReadConfigRejectsSymlinkAndInvalidJoinURL(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.env")
	if err := os.WriteFile(target, []byte("USER_BOT_TOKEN="+testUserBotToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.env")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if _, err := ReadConfig(link); err == nil {
		t.Fatal("symbolic-link configuration was accepted")
	}

	_, err := SaveConfig(filepath.Join(dir, "invalid.env"), ConfigInput{
		Token: testUserBotToken, RequiredChannel: "@market_channel",
		JoinURL: "http://t.me/market_channel",
	})
	if err == nil {
		t.Fatal("non-HTTPS join URL was accepted")
	}
	_, err = SaveConfig(filepath.Join(dir, "invalid-channel.env"), ConfigInput{
		Token: testUserBotToken, RequiredChannel: "not-a-channel",
		JoinURL: "https://t.me/market_channel",
	})
	if err == nil {
		t.Fatal("invalid required channel was accepted")
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReadConfigRejectsUnknownKeysAndInvalidLogLevels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user-bot.env")
	for _, payload := range []string{
		"USER_BOT_UNKNOWN=value\n",
		"USER_BOT_LOG_LEVEL=TRACE\n",
	} {
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(path); err == nil {
			t.Fatalf("invalid configuration was accepted: %q", payload)
		}
	}
}
