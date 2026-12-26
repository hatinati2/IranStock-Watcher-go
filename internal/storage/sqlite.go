package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store is the persistent SQLite store for the Go panel. Its manager tables
// intentionally retain the column names and constraints of the Python panel.
type Store struct {
	db   *sql.DB
	path string
}

type WatchItem struct {
	InstrumentCode string
	Symbol         string
	Name           string
	Flow           string
	AddedAt        string
}

type Message struct {
	ID             int64  `json:"id"`
	Source         string `json:"source"`
	ExternalID     string `json:"external_id"`
	Symbol         string `json:"symbol"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	PublishedAt    string `json:"published_at"`
	URL            string `json:"url"`
	CreatedAt      string `json:"created_at"`
	DeliveryCount  int    `json:"delivery_count"`
	SentCount      int    `json:"sent_count"`
	PendingCount   int    `json:"pending_count"`
	FailedCount    int    `json:"failed_count"`
	DeliveryStatus string `json:"delivery_status"`
}

var defaultSettings = map[string]string{
	"start_date":                 "",
	"poll_interval":              "45",
	"codal_interval":             "120",
	"codal_enabled":              "1",
	"send_history":               "1",
	"include_keywords":           "",
	"exclude_keywords":           "",
	"telegram_token":             "",
	"telegram_chat_id":           "",
	"telegram_channel_id":        "",
	"telegram_tsetmc_channel_id": "",
	"telegram_codal_channel_id":  "",
	"telegram_proxy":             "",
	"telegram_proxy_pool":        "",
	"telegram_api_id":            "",
	"telegram_api_hash":          "",
	"alerts_enabled":             "0",
	"alerts_telegram_token":      "",
	"alerts_telegram_chat_id":    "",
	"codal_provider_order":       "brsapi_codal,codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global",
	"codal_provider_enabled":     "codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global",
	"brsapi_api_key":             "",
	"brsapi_pages_per_cycle":     "10",
}

// Open creates or opens a manager database at path. It refuses to follow a
// symlink so a configuration mistake cannot redirect writes to an arbitrary file.
func Open(ctx context.Context, path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("database path is required")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0o750); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	if info, err := os.Lstat(absolutePath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, errors.New("database path must be a regular file, not a symlink")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect database path: %w", err)
	}

	file, err := os.OpenFile(absolutePath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("close newly opened database file: %w", err)
	}
	if err := os.Chmod(absolutePath, 0o600); err != nil {
		return nil, fmt.Errorf("set database file permissions: %w", err)
	}

	conn, err := sql.Open("sqlite", absolutePath)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	// SQLite permits one writer at a time. A single connection gives consistent
	// connection-local PRAGMA settings and is suitable for the small panel.
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)

	store := &Store{db: conn, path: absolutePath}
	if err := store.initialize(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) initialize(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `PRAGMA busy_timeout = 5000`); err != nil {
		return fmt.Errorf("configure SQLite busy timeout: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		return fmt.Errorf("enable SQLite foreign keys: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA journal_mode = WAL`); err != nil {
		return fmt.Errorf("enable SQLite WAL mode: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA synchronous = NORMAL`); err != nil {
		return fmt.Errorf("configure SQLite synchronous mode: %w", err)
	}

	statements := []string{
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS watchlist (
			ins_code TEXT PRIMARY KEY,
			symbol TEXT NOT NULL,
			name TEXT DEFAULT '',
			flow TEXT DEFAULT '',
			added_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS state (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source TEXT NOT NULL,
			external_id TEXT NOT NULL,
			symbol TEXT NOT NULL,
			title TEXT NOT NULL,
			body TEXT DEFAULT '',
			published_at TEXT DEFAULT '',
			url TEXT DEFAULT '',
			created_at TEXT NOT NULL,
			UNIQUE(source, external_id)
		)`,
		`CREATE TABLE IF NOT EXISTS deliveries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id INTEGER NOT NULL,
			destination TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			attempts INTEGER NOT NULL DEFAULT 0,
			next_attempt REAL NOT NULL DEFAULT 0,
			last_error TEXT DEFAULT '',
			sent_at TEXT DEFAULT '',
			UNIQUE(message_id, destination),
			FOREIGN KEY(message_id) REFERENCES messages(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_created ON messages(id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_deliveries_pending ON deliveries(status, next_attempt)`,
		`CREATE TABLE IF NOT EXISTS alert_outbox (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			created_at TEXT NOT NULL,
			event_key TEXT NOT NULL,
			severity TEXT NOT NULL,
			title TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			attempts INTEGER NOT NULL DEFAULT 0,
			next_attempt REAL NOT NULL DEFAULT 0,
			sent_at TEXT DEFAULT '',
			last_error TEXT DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_outbox_pending ON alert_outbox(status, next_attempt, id)`,
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin database initialization: %w", err)
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("initialize manager schema: %w", err)
		}
	}
	for key, value := range defaultSettings {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO settings(key, value) VALUES(?, ?)`, key, value,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("initialize default setting %q: %w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit database initialization: %w", err)
	}
	return nil
}

func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// Settings returns the known defaults merged with persisted settings.
func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	values := make(map[string]string, len(defaultSettings))
	for key, value := range defaultSettings {
		values[key] = value
	}
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("scan setting: %w", err)
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate settings: %w", err)
	}
	return values, nil
}

// SaveSettings updates only recognized keys. Separate form submissions can
// therefore update one settings group without clearing the other group.
func (s *Store) SaveSettings(ctx context.Context, values map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin settings transaction: %w", err)
	}
	for key, value := range values {
		if _, allowed := defaultSettings[key]; !allowed {
			continue
		}
		if len(value) > 65536 {
			_ = tx.Rollback()
			return fmt.Errorf("setting %q exceeds the maximum length", key)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO settings(key, value) VALUES(?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("save setting %q: %w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit settings: %w", err)
	}
	return nil
}

// SetState stores JSON, matching the Python panel's state_set representation.
func (s *Store) SetState(ctx context.Context, key string, value any) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("state key is required")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode state %q: %w", key, err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO state(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(raw),
	)
	if err != nil {
		return fmt.Errorf("save state %q: %w", key, err)
	}
	return nil
}

// GetState reads JSON state. found is false when the key does not exist.
func (s *Store) GetState(ctx context.Context, key string, destination any) (found bool, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT value FROM state WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read state %q: %w", key, err)
	}
	if err := json.Unmarshal([]byte(raw), destination); err != nil {
		return true, fmt.Errorf("decode state %q: %w", key, err)
	}
	return true, nil
}

func (s *Store) AddWatchItem(ctx context.Context, item WatchItem) (bool, error) {
	item.InstrumentCode = strings.TrimSpace(item.InstrumentCode)
	item.Symbol = strings.TrimSpace(item.Symbol)
	if item.InstrumentCode == "" || item.Symbol == "" {
		return false, errors.New("instrument code and symbol are required")
	}
	if item.AddedAt == "" {
		item.AddedAt = time.Now().Format(time.RFC3339)
	}
	result, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO watchlist(ins_code, symbol, name, flow, added_at)
		 VALUES(?, ?, ?, ?, ?)`,
		item.InstrumentCode, item.Symbol, item.Name, item.Flow, item.AddedAt,
	)
	if err != nil {
		return false, fmt.Errorf("add watch item: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check watch item insert: %w", err)
	}
	return affected == 1, nil
}

func (s *Store) DeleteWatchItem(ctx context.Context, instrumentCode string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM watchlist WHERE ins_code = ?`, strings.TrimSpace(instrumentCode))
	if err != nil {
		return false, fmt.Errorf("delete watch item: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check watch item deletion: %w", err)
	}
	return affected > 0, nil
}

func (s *Store) Watchlist(ctx context.Context) ([]WatchItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT ins_code, symbol, COALESCE(name, ''), COALESCE(flow, ''), added_at
		 FROM watchlist ORDER BY symbol COLLATE NOCASE, ins_code`,
	)
	if err != nil {
		return nil, fmt.Errorf("read watchlist: %w", err)
	}
	defer rows.Close()
	items := make([]WatchItem, 0)
	for rows.Next() {
		var item WatchItem
		if err := rows.Scan(&item.InstrumentCode, &item.Symbol, &item.Name, &item.Flow, &item.AddedAt); err != nil {
			return nil, fmt.Errorf("scan watch item: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate watchlist: %w", err)
	}
	return items, nil
}

// EnqueueMessage writes a market message and its delivery targets atomically.
// The UNIQUE(source, external_id) and UNIQUE(message_id, destination) constraints
// make repeated collector cycles safe and idempotent.
func (s *Store) EnqueueMessage(ctx context.Context, message Message, destinations []string) (id int64, inserted bool, err error) {
	message.Source = strings.TrimSpace(message.Source)
	message.ExternalID = strings.TrimSpace(message.ExternalID)
	if message.Source == "" || message.ExternalID == "" || strings.TrimSpace(message.Symbol) == "" || strings.TrimSpace(message.Title) == "" {
		return 0, false, errors.New("message source, external ID, symbol and title are required")
	}
	if message.CreatedAt == "" {
		message.CreatedAt = time.Now().Format(time.RFC3339)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, fmt.Errorf("begin message enqueue: %w", err)
	}
	result, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO messages(source, external_id, symbol, title, body, published_at, url, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		message.Source, message.ExternalID, message.Symbol, message.Title, message.Body,
		message.PublishedAt, message.URL, message.CreatedAt,
	)
	if err != nil {
		_ = tx.Rollback()
		return 0, false, fmt.Errorf("insert market message: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return 0, false, fmt.Errorf("check market message insert: %w", err)
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM messages WHERE source = ? AND external_id = ?`,
		message.Source, message.ExternalID,
	).Scan(&id); err != nil {
		_ = tx.Rollback()
		return 0, false, fmt.Errorf("read enqueued message ID: %w", err)
	}
	for _, destination := range destinations {
		destination = strings.TrimSpace(destination)
		if destination == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO deliveries(message_id, destination, status) VALUES(?, ?, 'pending')`,
			id, destination,
		); err != nil {
			_ = tx.Rollback()
			return 0, false, fmt.Errorf("enqueue delivery: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, fmt.Errorf("commit message enqueue: %w", err)
	}
	return id, affected == 1, nil
}

func (s *Store) Messages(ctx context.Context, limit int) ([]Message, error) {
	if limit < 1 || limit > 1000 {
		limit = 250
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, m.source, m.external_id, m.symbol, m.title,
		       COALESCE(m.body, ''), COALESCE(m.published_at, ''),
		       COALESCE(m.url, ''), m.created_at,
		       COUNT(d.id),
		       COALESCE(SUM(CASE WHEN d.status = 'sent' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN d.status IN ('pending', 'sending') THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN d.status = 'failed' THEN 1 ELSE 0 END), 0)
		FROM messages m
		LEFT JOIN deliveries d ON d.message_id = m.id
		GROUP BY m.id
		ORDER BY m.id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("read messages: %w", err)
	}
	defer rows.Close()
	messages := make([]Message, 0)
	for rows.Next() {
		var message Message
		if err := rows.Scan(
			&message.ID, &message.Source, &message.ExternalID, &message.Symbol,
			&message.Title, &message.Body, &message.PublishedAt, &message.URL,
			&message.CreatedAt, &message.DeliveryCount, &message.SentCount,
			&message.PendingCount, &message.FailedCount,
		); err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		switch {
		case message.DeliveryCount == 0:
			message.DeliveryStatus = "ذخیره شد"
		case message.SentCount == message.DeliveryCount:
			message.DeliveryStatus = "ارسال شد"
		case message.FailedCount > 0:
			message.DeliveryStatus = "نیازمند تلاش مجدد"
		default:
			message.DeliveryStatus = "در صف ارسال"
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate messages: %w", err)
	}
	return messages, nil
}

func (s *Store) MessageExternalIDs(ctx context.Context, source string) (map[string]struct{}, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, errors.New("message source is required")
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT external_id FROM messages WHERE source = ?`, source,
	)
	if err != nil {
		return nil, fmt.Errorf("read message external IDs for %s: %w", source, err)
	}
	defer rows.Close()

	ids := make(map[string]struct{})
	for rows.Next() {
		var externalID string
		if err := rows.Scan(&externalID); err != nil {
			return nil, fmt.Errorf("scan message external ID for %s: %w", source, err)
		}
		if externalID = strings.TrimSpace(externalID); externalID != "" {
			ids[externalID] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate message external IDs for %s: %w", source, err)
	}
	return ids, nil
}

func (s *Store) PendingDeliveryCount(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM deliveries WHERE status IN ('pending', 'sending')`,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count pending deliveries: %w", err)
	}
	return count, nil
}
