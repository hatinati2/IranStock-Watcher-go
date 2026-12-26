package userbot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type AdminUser struct {
	TelegramUserID int64
	Username       string
	FirstName      string
	AccessState    string
	CreatedAt      string
	LastSeenAt     string
	MemberStatus   string
	IsMember       bool
	CheckedAt      string
	SymbolCount    int
	Symbols        []Symbol
}

type UserAdminOverview struct {
	Available    bool
	Users        []AdminUser
	TotalUsers   int
	TotalSymbols int
}

type AdminLog struct {
	Timestamp     string
	Level         string
	Component     string
	Event         string
	Result        string
	CorrelationID string
	UserRefMasked string
	Details       string
}

type AlertLog struct {
	ID            int64
	Timestamp     string
	Level         string
	Component     string
	Event         string
	Result        string
	CorrelationID string
	UserRefMasked string
	Details       string
}

type LogAdminOverview struct {
	Available bool
	Logs      []AdminLog
	TotalLogs int
}

type AdminLogFilter struct {
	Level     string
	Component string
	Query     string
}

type StructuredLog struct {
	Timestamp     time.Time
	Level         string
	Component     string
	Event         string
	Result        string
	CorrelationID string
	UserID        string
	Details       map[string]any
}

const maxUserBotLogEntries = 10000

var sensitiveLogKey = regexp.MustCompile("(?i)(token|secret|password|api[_-]?(hash|key)|private[_-]?key|access[_-]?key|authorization|cookie|credential)")

func OpenReadOnlyStore(ctx context.Context, path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("user-bot database path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve user-bot database path: %w", err)
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("user-bot database must be a regular file, not a symlink")
	}
	dsn := (&url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open read-only user-bot database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	for _, statement := range []string{"PRAGMA busy_timeout = 5000", "PRAGMA query_only = ON"} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure read-only user-bot database: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) GetAdminUserOverview(ctx context.Context, query string) (UserAdminOverview, error) {
	result := UserAdminOverview{Available: true, Users: []AdminUser{}}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_bot_symbols").Scan(&result.TotalSymbols); err != nil {
		return result, fmt.Errorf("count user-bot symbols: %w", err)
	}

	rows, err := s.db.QueryContext(ctx,
		"SELECT u.telegram_user_id,u.username,u.first_name,u.access_state,u.created_at,u.last_seen_at,"+
			"COALESCE(m.member_status,'unknown'),COALESCE(m.is_member,0),COALESCE(m.checked_at,''),COUNT(s.ins_code) "+
			"FROM user_bot_users u LEFT JOIN user_bot_memberships m ON m.telegram_user_id=u.telegram_user_id "+
			"LEFT JOIN user_bot_symbols s ON s.telegram_user_id=u.telegram_user_id "+
			"GROUP BY u.telegram_user_id,m.member_status,m.is_member,m.checked_at ORDER BY u.last_seen_at DESC LIMIT 1000")
	if err != nil {
		return result, fmt.Errorf("query user-bot user overview: %w", err)
	}
	users := make([]AdminUser, 0)
	index := make(map[int64]int)
	for rows.Next() {
		var item AdminUser
		var member int
		if err := rows.Scan(&item.TelegramUserID, &item.Username, &item.FirstName, &item.AccessState, &item.CreatedAt, &item.LastSeenAt, &item.MemberStatus, &member, &item.CheckedAt, &item.SymbolCount); err != nil {
			_ = rows.Close()
			return result, fmt.Errorf("scan user-bot user overview: %w", err)
		}
		item.IsMember = member == 1
		item.Symbols = []Symbol{}
		index[item.TelegramUserID] = len(users)
		users = append(users, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return result, fmt.Errorf("iterate user-bot users: %w", err)
	}
	if err := rows.Close(); err != nil {
		return result, err
	}
	result.TotalUsers = len(users)

	symbolRows, err := s.db.QueryContext(ctx, "SELECT telegram_user_id,ins_code,symbol,name,flow,added_at FROM user_bot_symbols ORDER BY symbol COLLATE NOCASE")
	if err != nil {
		return result, fmt.Errorf("query user-bot private watchlists: %w", err)
	}
	for symbolRows.Next() {
		var userID int64
		var item Symbol
		if err := symbolRows.Scan(&userID, &item.InsCode, &item.Symbol, &item.Name, &item.Flow, &item.AddedAt); err != nil {
			_ = symbolRows.Close()
			return result, fmt.Errorf("scan user-bot private watchlist: %w", err)
		}
		if position, ok := index[userID]; ok {
			users[position].Symbols = append(users[position].Symbols, item)
		}
	}
	if err := symbolRows.Err(); err != nil {
		_ = symbolRows.Close()
		return result, err
	}
	if err := symbolRows.Close(); err != nil {
		return result, err
	}

	needle := normalizeUserBotSymbolKey(strings.TrimSpace(query))
	if needle != "" {
		filtered := make([]AdminUser, 0, len(users))
		for _, item := range users {
			var searchable strings.Builder
			fmt.Fprintf(&searchable, "%d %s %s", item.TelegramUserID, item.Username, item.FirstName)
			for _, symbol := range item.Symbols {
				searchable.WriteByte(' ')
				searchable.WriteString(symbol.Symbol)
				searchable.WriteByte(' ')
				searchable.WriteString(symbol.Name)
			}
			if strings.Contains(normalizeUserBotSymbolKey(searchable.String()), needle) {
				filtered = append(filtered, item)
			}
		}
		users = filtered
	}
	result.Users = users
	return result, nil
}

func (s *Store) GetAdminLogOverview(ctx context.Context, filter AdminLogFilter) (LogAdminOverview, error) {
	result := LogAdminOverview{Available: true, Logs: []AdminLog{}}
	filter.Level = strings.ToUpper(strings.TrimSpace(filter.Level))
	switch filter.Level {
	case "DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL":
	default:
		filter.Level = ""
	}
	filter.Component = strings.TrimSpace(filter.Component)
	if len(filter.Component) > 80 {
		filter.Component = filter.Component[:80]
	}
	filter.Query = strings.TrimSpace(filter.Query)
	if len(filter.Query) > 100 {
		filter.Query = filter.Query[:100]
	}

	clauses := make([]string, 0, 3)
	args := make([]any, 0, 7)
	if filter.Level != "" {
		clauses = append(clauses, "level=?")
		args = append(args, filter.Level)
	}
	if filter.Component != "" {
		clauses = append(clauses, "component LIKE ?")
		args = append(args, "%"+filter.Component+"%")
	}
	if filter.Query != "" {
		clauses = append(clauses, "(event LIKE ? OR result LIKE ? OR correlation_id LIKE ? OR details_json LIKE ? OR user_ref_masked LIKE ?)")
		needle := "%" + filter.Query + "%"
		for i := 0; i < 5; i++ {
			args = append(args, needle)
		}
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	var logsTable string
	if err := s.db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='user_bot_logs'").Scan(&logsTable); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return result, nil
		}
		return result, fmt.Errorf("inspect user-bot structured log table: %w", err)
	}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_bot_logs").Scan(&result.TotalLogs); err != nil {
		return result, fmt.Errorf("count user-bot structured logs: %w", err)
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT timestamp,level,component,event,result,correlation_id,user_ref_masked,details_json FROM user_bot_logs"+
			where+" ORDER BY id DESC LIMIT 300", args...)
	if err != nil {
		return result, fmt.Errorf("query user-bot structured logs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item AdminLog
		var raw string
		if err := rows.Scan(&item.Timestamp, &item.Level, &item.Component, &item.Event, &item.Result, &item.CorrelationID, &item.UserRefMasked, &raw); err != nil {
			return result, fmt.Errorf("scan user-bot structured log: %w", err)
		}
		item.Details = redactLogJSON(raw)
		result.Logs = append(result.Logs, item)
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("iterate user-bot structured logs: %w", err)
	}
	return result, nil
}

func (s *Store) AlertLogsAfter(ctx context.Context, afterID int64, limit int) (bool, int64, []AlertLog, error) {
	var table string
	if err := s.db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='user_bot_logs'").Scan(&table); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, 0, nil, nil
		}
		return false, 0, nil, fmt.Errorf("inspect user-bot alert log table: %w", err)
	}
	var latestID int64
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM user_bot_logs").Scan(&latestID); err != nil {
		return false, 0, nil, fmt.Errorf("read latest user-bot alert log ID: %w", err)
	}
	if limit <= 0 {
		return true, latestID, []AlertLog{}, nil
	}
	if limit > 250 {
		limit = 250
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT id,timestamp,level,component,event,result,correlation_id,user_ref_masked,details_json "+
			"FROM user_bot_logs WHERE id>? ORDER BY id ASC LIMIT ?", afterID, limit)
	if err != nil {
		return false, 0, nil, fmt.Errorf("query user-bot alert logs: %w", err)
	}
	defer rows.Close()
	logs := make([]AlertLog, 0, limit)
	for rows.Next() {
		var item AlertLog
		var raw string
		if err := rows.Scan(&item.ID, &item.Timestamp, &item.Level, &item.Component, &item.Event,
			&item.Result, &item.CorrelationID, &item.UserRefMasked, &raw); err != nil {
			return false, 0, nil, fmt.Errorf("scan user-bot alert log: %w", err)
		}
		item.Details = redactLogJSON(raw)
		logs = append(logs, item)
	}
	if err := rows.Err(); err != nil {
		return false, 0, nil, fmt.Errorf("iterate user-bot alert logs: %w", err)
	}
	return true, latestID, logs, nil
}

func (m *Manager) AlertLogsAfter(ctx context.Context, afterID int64, limit int) (bool, int64, []AlertLog, error) {
	result := []AlertLog{}
	store, err := OpenReadOnlyStore(ctx, m.userBotDatabasePath())
	if errors.Is(err, os.ErrNotExist) {
		return false, 0, result, nil
	}
	if err != nil {
		return false, 0, nil, err
	}
	defer store.Close()
	return store.AlertLogsAfter(ctx, afterID, limit)
}

func (s *Store) WriteStructuredLog(ctx context.Context, item StructuredLog) error {
	if item.Timestamp.IsZero() {
		item.Timestamp = time.Now()
	}
	item.Level = strings.ToUpper(strings.TrimSpace(item.Level))
	switch item.Level {
	case "DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL":
	default:
		return errors.New("invalid user-bot structured log level")
	}
	if item.Details == nil {
		item.Details = map[string]any{}
	}
	raw, err := json.Marshal(redactLogValue(item.Details))
	if err != nil {
		return fmt.Errorf("encode user-bot structured log details: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin user-bot structured log write: %w", err)
	}
	defer tx.Rollback()
	insertResult, err := tx.ExecContext(ctx,
		"INSERT INTO user_bot_logs(timestamp,level,component,event,result,correlation_id,user_ref_masked,details_json) VALUES(?,?,?,?,?,?,?,?)",
		item.Timestamp.UTC().Format(time.RFC3339Nano), item.Level, truncateUserValue(item.Component, 120), truncateUserValue(item.Event, 200),
		truncateUserValue(item.Result, 80), truncateUserValue(item.CorrelationID, 160), maskUserBotID(item.UserID), truncateUserValue(string(raw), 4000))
	if err != nil {
		return fmt.Errorf("write user-bot structured log: %w", err)
	}
	lastID, err := insertResult.LastInsertId()
	if err != nil {
		return fmt.Errorf("read latest user-bot structured log ID: %w", err)
	}
	cutoff := lastID - maxUserBotLogEntries
	if cutoff > 0 {
		if _, err := tx.ExecContext(ctx, "DELETE FROM user_bot_logs WHERE id <= ?", cutoff); err != nil {
			return fmt.Errorf("prune old user-bot structured logs: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit user-bot structured log: %w", err)
	}
	return nil
}

func maskUserBotID(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 4 {
		return "***"
	}
	return "***" + value[len(value)-4:]
}

func redactLogJSON(raw string) string {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return "{}"
	}
	encoded, err := json.Marshal(redactLogValue(value))
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func redactLogValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			if sensitiveLogKey.MatchString(key) {
				result[key] = "[REDACTED]"
			} else {
				result[key] = redactLogValue(item)
			}
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for i, item := range typed {
			result[i] = redactLogValue(item)
		}
		return result
	case string:
		return truncateUserValue(typed, 500)
	default:
		return value
	}
}

func (m *Manager) userBotDatabasePath() string {
	path := m.defaultDBPath
	if config, err := m.Config(); err == nil && strings.TrimSpace(config.DatabasePath) != "" {
		path = strings.TrimSpace(config.DatabasePath)
	}
	return path
}

func (m *Manager) UserAdminOverview(ctx context.Context, query string) (UserAdminOverview, error) {
	result := UserAdminOverview{Users: []AdminUser{}}
	store, err := OpenReadOnlyStore(ctx, m.userBotDatabasePath())
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	defer store.Close()
	return store.GetAdminUserOverview(ctx, query)
}

func (m *Manager) LogAdminOverview(ctx context.Context, filter AdminLogFilter) (LogAdminOverview, error) {
	result := LogAdminOverview{Logs: []AdminLog{}}
	store, err := OpenReadOnlyStore(ctx, m.userBotDatabasePath())
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	defer store.Close()
	return store.GetAdminLogOverview(ctx, filter)
}

type persistentLogHandler struct {
	store   *Store
	console slog.Handler
	attrs   []slog.Attr
	groups  []string
}

func newPersistentLogHandler(store *Store, console slog.Handler) slog.Handler {
	return &persistentLogHandler{store: store, console: console}
}

func (h *persistentLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.console.Enabled(ctx, level)
}

func (h *persistentLogHandler) Handle(ctx context.Context, record slog.Record) error {
	details := make(map[string]any)
	for _, attr := range h.attrs {
		h.collectAttr(details, attr, h.groups)
	}
	record.Attrs(func(attr slog.Attr) bool {
		h.collectAttr(details, attr, h.groups)
		return true
	})
	userID := ""
	correlationID := ""
	for _, key := range []string{"user_id", "telegram_user_id"} {
		if value, ok := details[key]; ok {
			userID = fmt.Sprint(value)
			delete(details, key)
			break
		}
	}
	if value, ok := details["correlation_id"]; ok {
		correlationID = fmt.Sprint(value)
		delete(details, "correlation_id")
	}

	// Render only sanitized attributes to stderr as well as persisting them.
	safeRecord := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	for key, value := range details {
		safeRecord.AddAttrs(slog.Any(key, value))
	}
	if userID != "" {
		safeRecord.AddAttrs(slog.String("user_ref_masked", maskUserBotID(userID)))
	}
	if correlationID != "" {
		safeRecord.AddAttrs(slog.String("correlation_id", correlationID))
	}
	consoleErr := h.console.Handle(ctx, safeRecord)

	level, result := "INFO", "ok"
	switch {
	case record.Level >= slog.LevelError:
		level, result = "ERROR", "failed"
	case record.Level >= slog.LevelWarn:
		level, result = "WARNING", "warning"
	case record.Level <= slog.LevelDebug:
		level = "DEBUG"
	}
	message := record.Message
	lower := strings.ToLower(message)
	if strings.Contains(lower, "delivery sent") || strings.Contains(lower, "broadcast delivery sent") {
		result = "sent"
	}
	if h.store == nil {
		return consoleErr
	}
	persistCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	writeErr := h.store.WriteStructuredLog(persistCtx, StructuredLog{
		Timestamp: record.Time, Level: level, Component: componentForUserBotLog(message),
		Event: message, Result: result, CorrelationID: correlationID, UserID: userID, Details: details,
	})
	if consoleErr != nil {
		return consoleErr
	}
	return writeErr
}

func (h *persistentLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := *h
	clone.attrs = append(append([]slog.Attr(nil), h.attrs...), attrs...)
	return &clone
}

func (h *persistentLogHandler) WithGroup(name string) slog.Handler {
	clone := *h
	if name != "" {
		clone.groups = append(append([]string(nil), h.groups...), name)
	}
	return &clone
}

func (h *persistentLogHandler) collectAttr(destination map[string]any, attr slog.Attr, parent []string) {
	attr.Value = attr.Value.Resolve()
	keyParts := append(append([]string(nil), parent...), attr.Key)
	if attr.Value.Kind() == slog.KindGroup {
		for _, child := range attr.Value.Group() {
			h.collectAttr(destination, child, keyParts)
		}
		return
	}
	key := strings.Join(keyParts, ".")
	lower := strings.ToLower(key)
	baseKey := lower
	if separator := strings.LastIndex(baseKey, "."); separator >= 0 {
		baseKey = baseKey[separator+1:]
	}
	if sensitiveLogKey.MatchString(lower) {
		destination[key] = "[REDACTED]"
		return
	}
	switch baseKey {
	case "user_id", "telegram_user_id", "correlation_id":
		switch attr.Value.Kind() {
		case slog.KindInt64:
			destination[baseKey] = fmt.Sprint(attr.Value.Int64())
		case slog.KindUint64:
			destination[baseKey] = fmt.Sprint(attr.Value.Uint64())
		default:
			destination[baseKey] = attr.Value.String()
		}
		return
	case "error":
		return
	}
	var value any
	switch attr.Value.Kind() {
	case slog.KindString:
		value = attr.Value.String()
	case slog.KindBool:
		value = attr.Value.Bool()
	case slog.KindInt64:
		value = attr.Value.Int64()
	case slog.KindUint64:
		value = attr.Value.Uint64()
	case slog.KindFloat64:
		value = attr.Value.Float64()
	case slog.KindDuration:
		value = attr.Value.Duration().String()
	case slog.KindTime:
		value = attr.Value.Time().UTC().Format(time.RFC3339Nano)
	case slog.KindAny:
		if _, ok := attr.Value.Any().(error); ok {
			return
		}
		value = fmt.Sprint(attr.Value.Any())
	default:
		value = attr.Value.String()
	}
	destination[key] = value
}

func componentForUserBotLog(message string) string {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "manual broadcast"):
		return "manual_broadcast"
	case strings.Contains(lower, "membership"):
		return "membership"
	case strings.Contains(lower, "codal"):
		return "codal_collector"
	case strings.Contains(lower, "tsetmc state"):
		return "tsetmc_state_collector"
	case strings.Contains(lower, "tsetmc"):
		return "tsetmc_collector"
	case strings.Contains(lower, "delivery") || strings.Contains(lower, "telegram"):
		return "telegram_delivery"
	case strings.Contains(lower, "update") || strings.Contains(lower, "polling") || strings.Contains(lower, "callback"):
		return "telegram_bot"
	default:
		return "user_bot"
	}
}
