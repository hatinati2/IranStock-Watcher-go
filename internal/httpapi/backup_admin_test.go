package httpapi

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/hatinati2/IranStock-Watcher-go/internal/compatbackup"
)

func TestBackupPageExportsPythonCompatibleZIPAndStagesImportWithoutTouchingLiveDB(t *testing.T) {
	server := newTestServer(t, "/iranstock")
	if err := server.store.SaveSettings(context.Background(), map[string]string{
		"telegram_token": "123456:MARKET_BOT_TOKEN_SECRET",
	}); err != nil {
		t.Fatal(err)
	}
	cookie := loginAsAdmin(t, server)

	pageReq := httptest.NewRequest(http.MethodGet, "/iranstock/backup", nil)
	pageReq.AddCookie(cookie)
	page := httptest.NewRecorder()
	server.Handler().ServeHTTP(page, pageReq)
	if page.Code != http.StatusOK ||
		!strings.Contains(page.Body.String(), "انتقال بین Python و Go") ||
		!strings.Contains(page.Body.String(), "رمزنگاری نشده") {
		t.Fatalf("backup page did not render: status=%d body=%s", page.Code, page.Body.String())
	}
	csrf := csrfFromHTML(t, page.Body.String())

	exportReq := httptest.NewRequest(http.MethodGet, "/iranstock/backup/export", nil)
	exportReq.AddCookie(cookie)
	export := httptest.NewRecorder()
	server.Handler().ServeHTTP(export, exportReq)
	if export.Code != http.StatusOK || export.Header().Get("Content-Type") != "application/zip" ||
		!strings.HasPrefix(export.Body.String(), "PK") {
		t.Fatalf("backup export failed: status=%d headers=%v", export.Code, export.Header())
	}
	if _, err := compatbackup.ValidatePythonCompatibleBackup(export.Body.Bytes()); err != nil {
		t.Fatalf("export is not Python-compatible full backup: %v", err)
	}

	liveBefore, err := os.ReadFile(server.store.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("csrf", csrf); err != nil {
		t.Fatal(err)
	}
	fileWriter, err := writer.CreateFormFile("backup_file", "python-full-backup.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fileWriter.Write(export.Body.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	importReq := httptest.NewRequest(http.MethodPost, "/iranstock/backup/import", &body)
	importReq.Header.Set("Content-Type", writer.FormDataContentType())
	importReq.AddCookie(cookie)
	imported := httptest.NewRecorder()
	server.Handler().ServeHTTP(imported, importReq)
	if imported.Code != http.StatusSeeOther ||
		!strings.HasPrefix(imported.Header().Get("Location"), "/iranstock/backup?staged=1&stage=restore-") {
		t.Fatalf("backup import staging failed: status=%d location=%q body=%s",
			imported.Code, imported.Header().Get("Location"), imported.Body.String())
	}
	location := imported.Header().Get("Location")
	stageID := strings.TrimPrefix(location, "/iranstock/backup?staged=1&stage=")
	stageReq := httptest.NewRequest(http.MethodGet, "/iranstock/backup?staged=1&stage="+stageID, nil)
	stageReq.AddCookie(cookie)
	stagePage := httptest.NewRecorder()
	server.Handler().ServeHTTP(stagePage, stageReq)
	if stagePage.Code != http.StatusOK ||
		!strings.Contains(stagePage.Body.String(), "بستهٔ بازیابی آماده است") ||
		!strings.Contains(stagePage.Body.String(), stageID) {
		t.Fatalf("staging result not visible: status=%d body=%s", stagePage.Code, stagePage.Body.String())
	}

	scriptReq := httptest.NewRequest(http.MethodGet, "/iranstock/backup/restore-script?id="+stageID, nil)
	scriptReq.AddCookie(cookie)
	script := httptest.NewRecorder()
	server.Handler().ServeHTTP(script, scriptReq)
	if script.Code != http.StatusOK ||
		!strings.Contains(script.Body.String(), "systemctl stop") ||
		!strings.Contains(script.Body.String(), "pre-restore") {
		t.Fatalf("restore script not available: status=%d body=%s", script.Code, script.Body.String())
	}
	liveAfter, err := os.ReadFile(server.store.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(liveBefore, liveAfter) {
		t.Fatal("backup import endpoint replaced the live manager database instead of staging")
	}
}

func TestBackupRestoreScriptRequiresAuthenticationAndSafeStageID(t *testing.T) {
	server := newTestServer(t, "/iranstock")
	anonymous := httptest.NewRecorder()
	server.Handler().ServeHTTP(anonymous,
		httptest.NewRequest(http.MethodGet, "/iranstock/backup/restore-script?id=restore-12345678", nil))
	if anonymous.Code != http.StatusSeeOther || anonymous.Header().Get("Location") != "/iranstock/login" {
		t.Fatalf("anonymous restore script response=%d location=%q", anonymous.Code, anonymous.Header().Get("Location"))
	}
	cookie := loginAsAdmin(t, server)
	bad := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/iranstock/backup/restore-script?id=../../etc/passwd", nil)
	req.AddCookie(cookie)
	server.Handler().ServeHTTP(bad, req)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("unsafe stage ID accepted: %d %s", bad.Code, bad.Body.String())
	}
}

func TestFullBackupLegacyRouteAliasesMatchPythonPanelPaths(t *testing.T) {
	server := newTestServer(t, "/iranstock")

	anonymous := httptest.NewRecorder()
	server.Handler().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/iranstock/full-backup", nil))
	if anonymous.Code != http.StatusSeeOther || anonymous.Header().Get("Location") != "/iranstock/login" {
		t.Fatalf("anonymous legacy backup page = %d %q", anonymous.Code, anonymous.Header().Get("Location"))
	}

	cookie := loginAsAdmin(t, server)
	pageRequest := httptest.NewRequest(http.MethodGet, "/iranstock/full-backup", nil)
	pageRequest.AddCookie(cookie)
	page := httptest.NewRecorder()
	server.Handler().ServeHTTP(page, pageRequest)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "انتقال بین Python و Go") {
		t.Fatalf("legacy backup page = %d body=%s", page.Code, page.Body.String())
	}
	csrf := csrfFromHTML(t, page.Body.String())

	exportRequest := httptest.NewRequest(http.MethodGet, "/iranstock/full-backup/download", nil)
	exportRequest.AddCookie(cookie)
	exported := httptest.NewRecorder()
	server.Handler().ServeHTTP(exported, exportRequest)
	if exported.Code != http.StatusOK || exported.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("legacy backup download = %d headers=%v", exported.Code, exported.Header())
	}
	if _, err := compatbackup.ValidatePythonCompatibleBackup(exported.Body.Bytes()); err != nil {
		t.Fatalf("legacy download did not produce Python-compatible ZIP: %v", err)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("csrf", csrf); err != nil {
		t.Fatal(err)
	}
	fileWriter, err := writer.CreateFormFile("backup_file", "iranstock-full-backup.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fileWriter.Write(exported.Body.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	restoreRequest := httptest.NewRequest(http.MethodPost, "/iranstock/full-backup/restore", &body)
	restoreRequest.Header.Set("Content-Type", writer.FormDataContentType())
	restoreRequest.AddCookie(cookie)
	restored := httptest.NewRecorder()
	server.Handler().ServeHTTP(restored, restoreRequest)
	if restored.Code != http.StatusSeeOther || !strings.HasPrefix(restored.Header().Get("Location"), "/iranstock/backup?staged=1&stage=restore-") {
		t.Fatalf("legacy restore alias did not stage archive: status=%d location=%q body=%s", restored.Code, restored.Header().Get("Location"), restored.Body.String())
	}
}
