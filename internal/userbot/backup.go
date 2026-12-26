package userbot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	UserBotBackupFormat      = "iranstock-user-bot-members"
	UserBotBackupVersion     = 1
	MaxUserBotBackupBytes    = 10 * 1024 * 1024
	maxUserBotBackupUsers    = 100_000
	maxUserBotBackupSymbols  = 500_000
	maxUserBotSymbolsPerUser = 2_000
)

type UserBotBackupError struct {
	message string
}

func (e *UserBotBackupError) Error() string { return e.message }

func backupError(message string) error { return &UserBotBackupError{message: message} }

type UserBotBackupResult struct {
	Users   int
	Symbols int
}

type backupSymbol struct {
	Flow    string "json:\"flow\""
	InsCode string "json:\"ins_code\""
	Name    string "json:\"name\""
	Symbol  string "json:\"symbol\""
}

type backupUser struct {
	ChatID         int64          "json:\"chat_id\""
	CreatedAt      string         "json:\"created_at\""
	FirstName      string         "json:\"first_name\""
	Symbols        []backupSymbol "json:\"symbols\""
	TelegramUserID int64          "json:\"telegram_user_id\""
	Username       string         "json:\"username\""
}

type backupPayload struct {
	CreatedAt   string       "json:\"created_at\""
	Format      string       "json:\"format\""
	Users       []backupUser "json:\"users\""
	UsersSHA256 string       "json:\"users_sha256\""
	Version     int          "json:\"version\""
}

func (s *Store) ExportMembersBackup(ctx context.Context, now time.Time) ([]byte, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin user-bot backup snapshot: %w", err)
	}
	defer tx.Rollback()

	users := make([]backupUser, 0)
	rows, err := tx.QueryContext(ctx,
		"SELECT telegram_user_id,chat_id,username,first_name,created_at "+
			"FROM user_bot_users ORDER BY telegram_user_id",
	)
	if err != nil {
		return nil, fmt.Errorf("query user-bot backup users: %w", err)
	}
	for rows.Next() {
		var item backupUser
		if err := rows.Scan(&item.TelegramUserID, &item.ChatID, &item.Username, &item.FirstName, &item.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan user-bot backup user: %w", err)
		}
		item.Symbols = []backupSymbol{}
		users = append(users, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate user-bot backup users: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close user-bot backup user rows: %w", err)
	}
	userIndex := make(map[int64]int, len(users))
	for i := range users {
		userIndex[users[i].TelegramUserID] = i
	}
	symbolRows, err := tx.QueryContext(ctx,
		"SELECT telegram_user_id,ins_code,symbol,name,flow "+
			"FROM user_bot_symbols ORDER BY telegram_user_id,symbol COLLATE NOCASE",
	)
	if err != nil {
		return nil, fmt.Errorf("query user-bot backup symbols: %w", err)
	}
	for symbolRows.Next() {
		var userID int64
		var item backupSymbol
		if err := symbolRows.Scan(&userID, &item.InsCode, &item.Symbol, &item.Name, &item.Flow); err != nil {
			_ = symbolRows.Close()
			return nil, fmt.Errorf("scan user-bot backup symbol: %w", err)
		}
		if index, ok := userIndex[userID]; ok {
			users[index].Symbols = append(users[index].Symbols, item)
		}
	}
	if err := symbolRows.Err(); err != nil {
		_ = symbolRows.Close()
		return nil, fmt.Errorf("iterate user-bot backup symbols: %w", err)
	}
	if err := symbolRows.Close(); err != nil {
		return nil, fmt.Errorf("close user-bot backup symbol rows: %w", err)
	}

	canonical, err := marshalPythonJSON(users, "")
	if err != nil {
		return nil, fmt.Errorf("encode user-bot backup checksum input: %w", err)
	}
	digest := sha256.Sum256(canonical)
	if now.IsZero() {
		now = time.Now()
	}
	payload := backupPayload{
		CreatedAt:   now.UTC().Format("2006-01-02T15:04:05+00:00"),
		Format:      UserBotBackupFormat,
		Users:       users,
		UsersSHA256: hex.EncodeToString(digest[:]),
		Version:     UserBotBackupVersion,
	}
	encoded, err := marshalPythonJSON(payload, "  ")
	if err != nil {
		return nil, fmt.Errorf("encode user-bot backup: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("finish user-bot backup snapshot: %w", err)
	}
	return append(encoded, '\n'), nil
}

func (s *Store) RestoreMembersBackup(ctx context.Context, rawBackup []byte, now time.Time) (UserBotBackupResult, error) {
	users, err := decodeUserBotBackup(rawBackup)
	if err != nil {
		return UserBotBackupResult{}, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowText := now.UTC().Format("2006-01-02T15:04:05+00:00")

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return UserBotBackupResult{}, fmt.Errorf("begin user-bot restore: %w", err)
	}
	defer tx.Rollback()

	result := UserBotBackupResult{Users: len(users)}
	for _, user := range users {
		_, err := tx.ExecContext(ctx,
			"INSERT INTO user_bot_users "+
				"(telegram_user_id,chat_id,username,first_name,access_state,created_at,last_seen_at) "+
				"VALUES(?,?,?,?, 'pending', ?, ?) "+
				"ON CONFLICT(telegram_user_id) DO UPDATE SET "+
				"chat_id=excluded.chat_id,username=excluded.username,first_name=excluded.first_name,"+
				"access_state='pending',last_seen_at=excluded.last_seen_at",
			user.TelegramUserID, user.ChatID, user.Username, user.FirstName, user.CreatedAt, nowText,
		)
		if err != nil {
			return UserBotBackupResult{}, restoreDBError(err)
		}

		_, err = tx.ExecContext(ctx,
			"UPDATE user_bot_deliveries SET status='skipped',attempts=attempts+1,"+
				"last_error='Pending delivery suppressed during user-bot restore.' "+
				"WHERE telegram_user_id=? AND status='pending'",
			user.TelegramUserID,
		)
		if err != nil {
			return UserBotBackupResult{}, restoreDBError(err)
		}

		for _, statement := range []string{
			"DELETE FROM user_bot_memberships WHERE telegram_user_id=?",
			"DELETE FROM user_bot_user_state WHERE telegram_user_id=?",
			"DELETE FROM user_bot_symbol_candidates WHERE telegram_user_id=?",
			"DELETE FROM user_bot_symbols WHERE telegram_user_id=?",
		} {
			if _, err := tx.ExecContext(ctx, statement, user.TelegramUserID); err != nil {
				return UserBotBackupResult{}, restoreDBError(err)
			}
		}
		for _, symbol := range user.Symbols {
			_, err := tx.ExecContext(ctx,
				"INSERT INTO user_bot_symbols(telegram_user_id,ins_code,symbol,name,flow,added_at) "+
					"VALUES(?,?,?,?,?,?) "+
					"ON CONFLICT(telegram_user_id,ins_code) DO UPDATE SET "+
					"symbol=excluded.symbol,name=excluded.name,flow=excluded.flow,added_at=excluded.added_at",
				user.TelegramUserID, symbol.InsCode, symbol.Symbol, symbol.Name, symbol.Flow, nowText,
			)
			if err != nil {
				return UserBotBackupResult{}, restoreDBError(err)
			}
			result.Symbols++
		}
	}
	if err := tx.Commit(); err != nil {
		return UserBotBackupResult{}, restoreDBError(err)
	}
	return result, nil
}

func restoreDBError(err error) error {
	return fmt.Errorf("بازیابی اطلاعات کاربران ناموفق بود؛ ساختار دیتابیس را بررسی کن: %w", err)
}

func decodeUserBotBackup(raw []byte) ([]backupUser, error) {
	if len(raw) > MaxUserBotBackupBytes {
		return nil, backupError("حجم فایل پشتیبان از حد مجاز ۱۰ مگابایت بیشتر است.")
	}
	if !utf8.Valid(raw) {
		return nil, backupError("فایل پشتیبان JSON معتبر نیست.")
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, backupError("فایل پشتیبان JSON معتبر نیست.")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, backupError("فایل پشتیبان JSON معتبر نیست.")
	}
	if payload == nil {
		return nil, backupError("ساختار فایل پشتیبان معتبر نیست.")
	}
	format, ok := payload["format"].(string)
	if !ok || format != UserBotBackupFormat {
		return nil, backupError("این فایل، پشتیبان کاربران ربات IranStock نیست.")
	}
	version, ok := numericValue(payload["version"])
	if !ok || version != UserBotBackupVersion {
		return nil, backupError("نسخه فایل پشتیبان پشتیبانی نمی‌شود.")
	}
	rawUsers, ok := payload["users"].([]any)
	if !ok || len(rawUsers) > maxUserBotBackupUsers {
		return nil, backupError("فهرست کاربران در فایل پشتیبان معتبر نیست.")
	}

	canonical, err := marshalPythonJSON(rawUsers, "")
	if err != nil {
		return nil, backupError("صحت فایل پشتیبان تأیید نشد.")
	}
	expected := sha256.Sum256(canonical)
	supplied, ok := payload["users_sha256"].(string)
	expectedText := hex.EncodeToString(expected[:])
	if !ok || len(supplied) != len(expectedText) ||
		subtle.ConstantTimeCompare([]byte(supplied), []byte(expectedText)) != 1 {
		return nil, backupError("صحت فایل پشتیبان تأیید نشد.")
	}

	users := make([]backupUser, 0, len(rawUsers))
	seenUsers := make(map[int64]struct{}, len(rawUsers))
	totalSymbols := 0
	for _, rawUser := range rawUsers {
		userMap, ok := rawUser.(map[string]any)
		if !ok {
			return nil, backupError("رکورد کاربر در فایل پشتیبان معتبر نیست.")
		}
		userID, err := validBackupID(userMap["telegram_user_id"], "کاربر")
		if err != nil {
			return nil, err
		}
		chatID, err := validBackupID(userMap["chat_id"], "گفت‌وگو")
		if err != nil {
			return nil, err
		}
		if chatID != userID {
			return nil, backupError("در ربات خصوصی، شناسه گفت‌وگو باید با شناسه کاربر یکسان باشد.")
		}
		if _, exists := seenUsers[userID]; exists {
			return nil, backupError("شناسه کاربر تکراری در فایل پشتیبان وجود دارد.")
		}
		seenUsers[userID] = struct{}{}

		createdAt, err := validBackupTimestamp(userMap["created_at"])
		if err != nil {
			return nil, err
		}
		username, err := optionalBackupText(userMap, "username", "نام کاربری", 64)
		if err != nil {
			return nil, err
		}
		firstName, err := optionalBackupText(userMap, "first_name", "نام", 128)
		if err != nil {
			return nil, err
		}
		rawSymbols, exists := userMap["symbols"]
		if !exists {
			rawSymbols = []any{}
		}
		symbolList, ok := rawSymbols.([]any)
		if !ok || len(symbolList) > maxUserBotSymbolsPerUser {
			return nil, backupError("فهرست نمادهای یک کاربر معتبر نیست.")
		}

		user := backupUser{
			TelegramUserID: userID,
			ChatID:         chatID,
			Username:       username,
			FirstName:      firstName,
			CreatedAt:      createdAt,
			Symbols:        make([]backupSymbol, 0, len(symbolList)),
		}
		seenCodes := make(map[string]struct{}, len(symbolList))
		for _, rawSymbol := range symbolList {
			symbolMap, ok := rawSymbol.(map[string]any)
			if !ok {
				return nil, backupError("رکورد نماد در فایل پشتیبان معتبر نیست.")
			}
			insCode, err := validBackupText(symbolMap["ins_code"], "کد نماد", 64, true)
			if err != nil {
				return nil, err
			}
			if _, exists := seenCodes[insCode]; exists {
				return nil, backupError("کد نماد تکراری برای یک کاربر وجود دارد.")
			}
			seenCodes[insCode] = struct{}{}
			symbolName, err := optionalBackupText(symbolMap, "name", "نام شرکت", 256)
			if err != nil {
				return nil, err
			}
			flow, err := optionalBackupText(symbolMap, "flow", "بازار", 128)
			if err != nil {
				return nil, err
			}
			symbol, err := validBackupText(symbolMap["symbol"], "نماد", 64, true)
			if err != nil {
				return nil, err
			}
			user.Symbols = append(user.Symbols, backupSymbol{
				InsCode: insCode, Symbol: symbol, Name: symbolName, Flow: flow,
			})
		}
		totalSymbols += len(user.Symbols)
		if totalSymbols > maxUserBotBackupSymbols {
			return nil, backupError("تعداد کل نمادها در فایل پشتیبان بیش از حد مجاز است.")
		}
		users = append(users, user)
	}
	return users, nil
}

func optionalBackupText(values map[string]any, key, name string, maxLength int) (string, error) {
	value, exists := values[key]
	if !exists {
		value = ""
	}
	return validBackupText(value, name, maxLength, false)
}

func validBackupText(value any, name string, maxLength int, required bool) (string, error) {
	raw, ok := value.(string)
	if !ok {
		return "", backupError("فیلد " + name + " باید متن باشد.")
	}
	result := strings.TrimSpace(raw)
	if required && result == "" {
		return "", backupError("فیلد " + name + " خالی است.")
	}
	if utf8.RuneCountInString(result) > maxLength {
		return "", backupError("فیلد " + name + " بیش از حد طولانی است.")
	}
	for _, char := range result {
		if char < 32 && char != '\t' && char != '\n' && char != '\r' {
			return "", backupError("فیلد " + name + " نویسه نامعتبر دارد.")
		}
	}
	return result, nil
}

func validBackupID(value any, name string) (int64, error) {
	switch typed := value.(type) {
	case json.Number:
		if result, err := strconv.ParseInt(typed.String(), 10, 64); err == nil && result > 0 {
			return result, nil
		}
		if parsed, err := strconv.ParseFloat(typed.String(), 64); err == nil &&
			!math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed > 0 && parsed < math.Exp2(63) {
			result := int64(parsed)
			if result > 0 {
				return result, nil
			}
		}
	case string:
		if result, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil && result > 0 {
			return result, nil
		}
	case float64:
		if !math.IsNaN(typed) && !math.IsInf(typed, 0) && typed > 0 && typed < math.Exp2(63) {
			result := int64(typed)
			if result > 0 {
				return result, nil
			}
		}
	case int64:
		if typed > 0 {
			return typed, nil
		}
	}
	return 0, backupError("شناسه " + name + " نامعتبر است یا خارج از محدوده است.")
}

func validBackupTimestamp(value any) (string, error) {
	result, err := validBackupText(value, "عضویت", 64, true)
	if err != nil {
		return "", err
	}
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if _, parseErr := time.Parse(layout, result); parseErr == nil {
			return result, nil
		}
	}
	return "", backupError("زمان عضویت معتبر نیست.")
}

func numericValue(value any) (int, bool) {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := strconv.ParseFloat(typed.String(), 64)
		return int(parsed), err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed == 1
	case float64:
		return int(typed), !math.IsNaN(typed) && !math.IsInf(typed, 0) && typed == 1
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

func marshalPythonJSON(value any, indent string) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if indent != "" {
		encoder.SetIndent("", indent)
	}
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	encoded := bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'})
	encoded = bytes.ReplaceAll(encoded, []byte("\\u2028"), []byte("\u2028"))
	encoded = bytes.ReplaceAll(encoded, []byte("\\u2029"), []byte("\u2029"))
	return append([]byte(nil), encoded...), nil
}

func (m *Manager) ExportMembersBackup(ctx context.Context) ([]byte, error) {
	path := m.userBotDatabasePath()
	if err := m.ensureUserBotDatabaseIndependent(path); err != nil {
		return nil, err
	}
	store, err := OpenReadOnlyStore(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		initializer, openErr := OpenStore(ctx, path)
		if openErr != nil {
			return nil, openErr
		}
		if closeErr := initializer.Close(); closeErr != nil {
			return nil, closeErr
		}
		store, err = OpenReadOnlyStore(ctx, path)
	}
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return store.ExportMembersBackup(ctx, time.Now())
}

func (m *Manager) RestoreMembersBackup(ctx context.Context, rawBackup []byte) (UserBotBackupResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active || m.starting {
		return UserBotBackupResult{}, errors.New("برای جلوگیری از تداخل با صف و پردازش ربات، ابتدا سرویس را متوقف کن.")
	}
	path := m.userBotDatabasePath()
	if err := m.ensureUserBotDatabaseIndependent(path); err != nil {
		return UserBotBackupResult{}, err
	}
	store, err := OpenStore(ctx, path)
	if err != nil {
		return UserBotBackupResult{}, err
	}
	defer store.Close()
	return store.RestoreMembersBackup(ctx, rawBackup, time.Now())
}

func (m *Manager) ensureUserBotDatabaseIndependent(path string) error {
	if m.panelStore == nil || strings.TrimSpace(m.panelStore.Path()) == "" {
		return nil
	}
	panelPath, err := filepath.Abs(m.panelStore.Path())
	if err != nil {
		return fmt.Errorf("resolve manager database path: %w", err)
	}
	userPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve user-bot database path: %w", err)
	}
	if filepath.Clean(panelPath) == filepath.Clean(userPath) {
		return errors.New("دیتابیس ربات کاربران باید از دیتابیس اصلی پنل جدا باشد.")
	}
	panelInfo, panelErr := os.Stat(panelPath)
	userInfo, userErr := os.Stat(userPath)
	if userErr == nil && panelErr == nil && os.SameFile(panelInfo, userInfo) {
		return errors.New("دیتابیس ربات کاربران نباید hard link یا alias دیتابیس اصلی پنل باشد.")
	}
	if panelErr != nil && !errors.Is(panelErr, os.ErrNotExist) {
		return fmt.Errorf("inspect manager database: %w", panelErr)
	}
	if userErr != nil && !errors.Is(userErr, os.ErrNotExist) {
		return fmt.Errorf("inspect user-bot database: %w", userErr)
	}
	return nil
}
