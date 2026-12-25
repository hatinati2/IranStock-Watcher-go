package compatbackup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type restoreScriptFixture struct {
	root       string
	scriptPath string
	logPath    string
	markerPath string
	cfg        Config
	live       map[string]string
	staged     map[string]string
}

func newRestoreScriptFixture(t *testing.T, withConfig bool) *restoreScriptFixture {
	t.Helper()
	root := t.TempDir()
	stage := filepath.Join(root, "staging")
	dataDir := filepath.Join(root, "data")
	envDir := filepath.Join(root, "etc", "default")
	for _, dir := range []string{stage, dataDir, envDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{
		ManagerDBPath:     filepath.Join(dataDir, "iranstock.sqlite3"),
		UserBotDBPath:     filepath.Join(dataDir, "user-bot.sqlite3"),
		UserBotConfigPath: filepath.Join(dataDir, "user-bot.env"),
		GoEnvFile:         filepath.Join(envDir, "iranstock-watcher-go"),
		ServiceName:       "iranstock-restore-test.service",
		ServiceUser:       strconv.Itoa(os.Getuid()),
		ServiceGroup:      strconv.Itoa(os.Getgid()),
	}
	live := map[string]string{
		cfg.ManagerDBPath:          "old-manager-db",
		cfg.ManagerDBPath + "-wal": "old-manager-wal",
		cfg.ManagerDBPath + "-shm": "old-manager-shm",
		cfg.UserBotDBPath:          "old-user-bot-db",
		cfg.UserBotDBPath + "-wal": "old-user-bot-wal",
		cfg.UserBotDBPath + "-shm": "old-user-bot-shm",
		cfg.GoEnvFile:              "old-go-environment",
	}
	if withConfig {
		live[cfg.UserBotConfigPath] = "old-user-bot-config"
	}
	for path, value := range live {
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	staged := map[string]string{
		filepath.Join(stage, "restore-manager.sqlite3"):  "new-manager-db",
		filepath.Join(stage, "restore-user-bot.sqlite3"): "new-user-bot-db",
		filepath.Join(stage, "restore-user-bot.env"):     "new-user-bot-config",
		filepath.Join(stage, "iranstock-watcher-go.env"): "new-go-environment",
	}
	for path, value := range staged {
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result := RestoreResult{
		StageDir:               stage,
		ManagerDBStagePath:     filepath.Join(stage, "restore-manager.sqlite3"),
		UserBotDBStagePath:     filepath.Join(stage, "restore-user-bot.sqlite3"),
		UserBotConfigStagePath: filepath.Join(stage, "restore-user-bot.env"),
		GoEnvStagePath:         filepath.Join(stage, "iranstock-watcher-go.env"),
	}
	scriptPath := filepath.Join(root, "apply-restore.sh")
	if err := os.WriteFile(scriptPath, []byte(renderApplyScript(result, cfg)), 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("bash", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("generated restore script has invalid Bash syntax: %v: %s", err, output)
	}
	return &restoreScriptFixture{
		root: root, scriptPath: scriptPath,
		logPath:    filepath.Join(root, "systemctl.log"),
		markerPath: filepath.Join(root, "first-start-failed"),
		cfg:        cfg, live: live, staged: staged,
	}
}

func (f *restoreScriptFixture) fakeSystemctl(t *testing.T) string {
	t.Helper()
	binDir := filepath.Join(f.root, "fake-bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mock := strings.Join([]string{
		"#!/usr/bin/env bash",
		"set -euo pipefail",
		"printf '%s\\n' \"$*\" >> \"$RESTORE_TEST_LOG\"",
		"if [[ \"$1\" == \"stop\" && \"${RESTORE_TEST_FAIL_STOP:-0}\" == \"1\" ]]; then exit 31; fi",
		"if [[ \"$1\" == \"start\" && \"${RESTORE_TEST_FAIL_FIRST_START:-0}\" == \"1\" && ! -e \"$RESTORE_TEST_MARKER\" ]]; then",
		"  : > \"$RESTORE_TEST_MARKER\"",
		"  exit 32",
		"fi",
		"exit 0",
	}, "\n") + "\n"
	path := filepath.Join(binDir, "systemctl")
	if err := os.WriteFile(path, []byte(mock), 0o700); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func runRestoreScriptAsRoot(t *testing.T, f *restoreScriptFixture, binDir string, extra map[string]string) (string, error) {
	t.Helper()
	path := binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"PATH":                path,
		"RESTORE_TEST_LOG":    f.logPath,
		"RESTORE_TEST_MARKER": f.markerPath,
	}
	for key, value := range extra {
		env[key] = value
	}
	var command *exec.Cmd
	if os.Geteuid() == 0 {
		command = exec.Command(bash, f.scriptPath)
		command.Env = os.Environ()
		for key, value := range env {
			command.Env = append(command.Env, key+"="+value)
		}
	} else {
		sudo, lookupErr := exec.LookPath("sudo")
		if lookupErr != nil {
			t.Skip("restore apply integration tests require root or passwordless sudo")
		}
		args := []string{"-n", "env"}
		for key, value := range env {
			args = append(args, key+"="+value)
		}
		args = append(args, bash, f.scriptPath)
		command = exec.Command(sudo, args...)
	}
	output, runErr := command.CombinedOutput()
	if os.Geteuid() != 0 {
		sudo, lookupErr := exec.LookPath("sudo")
		if lookupErr != nil {
			t.Fatalf("sudo disappeared after root test execution: %v", lookupErr)
		}
		owner := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
		cleanup := exec.Command(sudo, "-n", "chown", "-R", owner, "--", f.root)
		if cleanupOutput, cleanupErr := cleanup.CombinedOutput(); cleanupErr != nil {
			t.Fatalf("restore temporary test directory ownership: %v: %s", cleanupErr, cleanupOutput)
		}
	}
	return string(output), runErr
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s content = %q, want %q", path, got, want)
	}
}

func assertOriginalFiles(t *testing.T, f *restoreScriptFixture) {
	t.Helper()
	for path, want := range f.live {
		assertFileContent(t, path, want)
	}
	if _, existed := f.live[f.cfg.UserBotConfigPath]; !existed {
		if _, err := os.Lstat(f.cfg.UserBotConfigPath); !os.IsNotExist(err) {
			t.Fatalf("file %s should have been removed during rollback; stat error=%v", f.cfg.UserBotConfigPath, err)
		}
	}
}

func TestGeneratedRestoreScriptAppliesFilesAndKeepsProtectedRollbackCopy(t *testing.T) {
	f := newRestoreScriptFixture(t, true)
	binDir := f.fakeSystemctl(t)
	output, err := runRestoreScriptAsRoot(t, f, binDir, nil)
	if err != nil {
		t.Fatalf("restore script failed: %v\n%s", err, output)
	}
	assertFileContent(t, f.cfg.ManagerDBPath, "new-manager-db")
	assertFileContent(t, f.cfg.UserBotDBPath, "new-user-bot-db")
	assertFileContent(t, f.cfg.UserBotConfigPath, "new-user-bot-config")
	assertFileContent(t, f.cfg.GoEnvFile, "new-go-environment")
	for _, path := range []string{
		f.cfg.ManagerDBPath + "-wal", f.cfg.ManagerDBPath + "-shm",
		f.cfg.UserBotDBPath + "-wal", f.cfg.UserBotDBPath + "-shm",
	} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("old SQLite sidecar %s should not survive successful replacement; error=%v", path, err)
		}
	}
	rollbackDirs, err := filepath.Glob(filepath.Join(filepath.Dir(f.cfg.ManagerDBPath), "pre-restore-*"))
	if err != nil || len(rollbackDirs) != 1 {
		t.Fatalf("expected one rollback directory, got %v (err=%v)", rollbackDirs, err)
	}
	info, err := os.Stat(rollbackDirs[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("rollback directory permissions = %o, want 700", info.Mode().Perm())
	}
	for path, want := range f.live {
		name := ""
		switch path {
		case f.cfg.ManagerDBPath:
			name = "manager.db"
		case f.cfg.ManagerDBPath + "-wal":
			name = "manager-wal"
		case f.cfg.ManagerDBPath + "-shm":
			name = "manager-shm"
		case f.cfg.UserBotDBPath:
			name = "user-bot.db"
		case f.cfg.UserBotDBPath + "-wal":
			name = "user-bot-wal"
		case f.cfg.UserBotDBPath + "-shm":
			name = "user-bot-shm"
		case f.cfg.UserBotConfigPath:
			name = "user-bot.env"
		case f.cfg.GoEnvFile:
			name = "go.env"
		}
		assertFileContent(t, filepath.Join(rollbackDirs[0], name), want)
		backupInfo, err := os.Stat(filepath.Join(rollbackDirs[0], name))
		if err != nil {
			t.Fatal(err)
		}
		if backupInfo.Mode().Perm() != 0o600 {
			t.Fatalf("rollback file %s permissions = %o, want 600", name, backupInfo.Mode().Perm())
		}
	}
	if !strings.Contains(output, "service is active") {
		t.Fatalf("successful restore did not report active service: %s", output)
	}
}

func TestGeneratedRestoreScriptRestoresEveryOriginalFileWhenNewServiceFails(t *testing.T) {
	f := newRestoreScriptFixture(t, false)
	binDir := f.fakeSystemctl(t)
	output, err := runRestoreScriptAsRoot(t, f, binDir, map[string]string{"RESTORE_TEST_FAIL_FIRST_START": "1"})
	if err == nil {
		t.Fatalf("expected the first service start to fail: %s", output)
	}
	assertOriginalFiles(t, f)
	starts := 0
	log, readErr := os.ReadFile(f.logPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, line := range strings.Split(string(log), "\n") {
		if line == "start iranstock-restore-test.service" {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("expected failed new start plus successful old-service restart, got %d starts:\n%s", starts, log)
	}
	if !strings.Contains(output, "rolling back original files") ||
		!strings.Contains(output, "Original files restored and service started") {
		t.Fatalf("rollback result was not reported clearly: %s", output)
	}
}

func TestGeneratedRestoreScriptRestartsOriginalServiceWhenStopFails(t *testing.T) {
	f := newRestoreScriptFixture(t, true)
	binDir := f.fakeSystemctl(t)
	output, err := runRestoreScriptAsRoot(t, f, binDir, map[string]string{"RESTORE_TEST_FAIL_STOP": "1"})
	if err == nil {
		t.Fatalf("expected service stop failure: %s", output)
	}
	assertOriginalFiles(t, f)
	log, readErr := os.ReadFile(f.logPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !strings.Contains(string(log), "stop iranstock-restore-test.service") ||
		!strings.Contains(string(log), "start iranstock-restore-test.service") {
		t.Fatalf("original service was not restarted after stop failure: %s", log)
	}
}

func TestGeneratedRestoreScriptRejectsSymlinkedTargetDirectoryBeforeStopping(t *testing.T) {
	f := newRestoreScriptFixture(t, true)
	realDir := filepath.Join(f.root, "real-config")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(f.root, "linked-config")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	f.cfg.UserBotConfigPath = filepath.Join(linkDir, "user-bot.env")
	result := RestoreResult{StageDir: filepath.Join(f.root, "staging")}
	if err := os.WriteFile(f.scriptPath, []byte(renderApplyScript(result, f.cfg)), 0o700); err != nil {
		t.Fatal(err)
	}
	binDir := f.fakeSystemctl(t)
	output, err := runRestoreScriptAsRoot(t, f, binDir, nil)
	if err == nil {
		t.Fatalf("symlinked target directory should be rejected: %s", output)
	}
	if _, statErr := os.Stat(f.logPath); !os.IsNotExist(statErr) {
		t.Fatalf("systemctl must not run when a destination path is unsafe; stat error=%v", statErr)
	}
}
