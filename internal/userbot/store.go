package userbot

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

type Store struct {
	db *sql.DB
}

type User struct {
	TelegramUserID int64
	ChatID         int64
	Username       string
	FirstName      string
	AccessState    string
	LastSeenAt     string
}

type Symbol struct {
	InsCode string
	Symbol  string
	Name    string
	Flow    string
	AddedAt string
}

type SymbolCandidate struct {
	InsCode   string
	Symbol    string
	Name      string
	Flow      string
	ExpiresAt float64
}

type MarketMessage struct {
	Source         string
	ExternalID     string
	InsCode        string
	Symbol         string
	Title          string
	Body           string
	PublishedAt    string
	URL            string
	PublishedEpoch *float64
}

const maxUserBotNotificationAge = 72 * time.Hour

func OpenStore(ctx context.Context, path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("user-bot database path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve user-bot database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolute), 0o750); err != nil {
		return nil, fmt.Errorf("create user-bot database directory: %w", err)
	}
	if info, err := os.Lstat(absolute); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, errors.New("user-bot database must be a regular file, not a symlink")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect user-bot database: %w", err)
	}
	file, err := os.OpenFile(absolute, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create user-bot database: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("close user-bot database: %w", err)
	}
	if err := os.Chmod(absolute, 0o600); err != nil {
		return nil, fmt.Errorf("protect user-bot database: %w", err)
	}
	db, err := sql.Open("sqlite", absolute)
	if err != nil {
		return nil, fmt.Errorf("open user-bot SQLite database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	store := &Store{db: db}
	for _, statement := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
		"PRAGMA journal_mode = WAL",
		"PRAGMA synchronous = NORMAL",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure user-bot SQLite: %w", err)
		}
	}
	schema := []string{
		"CREATE TABLE IF NOT EXISTS user_bot_users (" +
			"telegram_user_id INTEGER PRIMARY KEY, chat_id INTEGER NOT NULL, " +
			"username TEXT NOT NULL DEFAULT '', first_name TEXT NOT NULL DEFAULT '', " +
			"access_state TEXT NOT NULL DEFAULT 'pending' CHECK(access_state IN ('pending','active','blocked')), " +
			"created_at TEXT NOT NULL, last_seen_at TEXT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS user_bot_memberships (" +
			"telegram_user_id INTEGER PRIMARY KEY, channel_id TEXT NOT NULL, " +
			"member_status TEXT NOT NULL DEFAULT 'unknown', is_member INTEGER NOT NULL DEFAULT 0 CHECK(is_member IN (0,1)), " +
			"checked_at TEXT NOT NULL, valid_until REAL NOT NULL DEFAULT 0, last_error_code INTEGER, " +
			"FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE TABLE IF NOT EXISTS user_bot_symbols (" +
			"telegram_user_id INTEGER NOT NULL, ins_code TEXT NOT NULL, symbol TEXT NOT NULL, " +
			"name TEXT NOT NULL DEFAULT '', flow TEXT NOT NULL DEFAULT '', added_at TEXT NOT NULL, " +
			"PRIMARY KEY(telegram_user_id, ins_code), " +
			"FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_symbols_ins_code ON user_bot_symbols(ins_code)",
		"CREATE TABLE IF NOT EXISTS user_bot_symbol_candidates (" +
			"telegram_user_id INTEGER NOT NULL, ins_code TEXT NOT NULL, symbol TEXT NOT NULL, " +
			"name TEXT NOT NULL DEFAULT '', flow TEXT NOT NULL DEFAULT '', expires_at REAL NOT NULL, " +
			"PRIMARY KEY(telegram_user_id, ins_code), " +
			"FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE TABLE IF NOT EXISTS user_bot_user_state (" +
			"telegram_user_id INTEGER NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, updated_at TEXT NOT NULL, " +
			"PRIMARY KEY(telegram_user_id, key), " +
			"FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE TABLE IF NOT EXISTS user_bot_updates (update_id INTEGER PRIMARY KEY, processed_at TEXT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS user_bot_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS user_bot_messages (" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT, source TEXT NOT NULL CHECK(source IN ('tsetmc','codal')), " +
			"external_id TEXT NOT NULL, ins_code TEXT NOT NULL, symbol TEXT NOT NULL, title TEXT NOT NULL, " +
			"body TEXT NOT NULL DEFAULT '', published_at TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '', " +
			"published_epoch REAL, created_at TEXT NOT NULL, UNIQUE(source,external_id))",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_tsetmc_content_lookup " +
			"ON user_bot_messages(ins_code,published_epoch) " +
			"WHERE source='tsetmc' AND published_epoch IS NOT NULL",
		"CREATE TABLE IF NOT EXISTS user_bot_deliveries (" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT, message_id INTEGER NOT NULL, telegram_user_id INTEGER NOT NULL, " +
			"status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','sent','failed','skipped')), " +
			"attempts INTEGER NOT NULL DEFAULT 0, next_attempt REAL NOT NULL DEFAULT 0, eligible_after REAL NOT NULL DEFAULT 0, " +
			"last_error TEXT NOT NULL DEFAULT '', sent_at TEXT NOT NULL DEFAULT '', failed_at TEXT NOT NULL DEFAULT '', " +
			"UNIQUE(message_id,telegram_user_id), FOREIGN KEY(message_id) REFERENCES user_bot_messages(id) ON DELETE CASCADE, " +
			"FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_deliveries_pending ON user_bot_deliveries(status,next_attempt)",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_deliveries_sent_at ON user_bot_deliveries(sent_at)",
		"CREATE TABLE IF NOT EXISTS user_bot_manual_broadcasts (" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT, message TEXT NOT NULL, " +
			"target TEXT NOT NULL DEFAULT 'unverified_membership' CHECK(target='unverified_membership'), " +
			"status TEXT NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','sending','completed','completed_with_errors')), " +
			"target_count INTEGER NOT NULL DEFAULT 0, " +
			"created_at TEXT NOT NULL, completed_at TEXT NOT NULL DEFAULT '')",
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_user_bot_manual_broadcast_single_active " +
			"ON user_bot_manual_broadcasts(target) WHERE status IN ('queued','sending')",
		"CREATE TABLE IF NOT EXISTS user_bot_manual_broadcast_deliveries (" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT, broadcast_id INTEGER NOT NULL, " +
			"telegram_user_id INTEGER NOT NULL, chat_id INTEGER NOT NULL, " +
			"status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','sent','failed')), " +
			"attempts INTEGER NOT NULL DEFAULT 0, next_attempt REAL NOT NULL DEFAULT 0, " +
			"last_error TEXT NOT NULL DEFAULT '', sent_at TEXT NOT NULL DEFAULT '', " +
			"UNIQUE(broadcast_id,telegram_user_id), " +
			"FOREIGN KEY(broadcast_id) REFERENCES user_bot_manual_broadcasts(id) ON DELETE CASCADE, " +
			"FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_manual_delivery_pending " +
			"ON user_bot_manual_broadcast_deliveries(status,next_attempt,id)",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_manual_broadcasts_recent " +
			"ON user_bot_manual_broadcasts(id DESC)",
		"CREATE TABLE IF NOT EXISTS user_bot_bot_sends (" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT, status TEXT NOT NULL CHECK(status IN ('sent','failed')), " +
			"occurred_at TEXT NOT NULL, error_type TEXT NOT NULL DEFAULT '')",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_bot_sends_time ON user_bot_bot_sends(occurred_at,status)",
		"CREATE TABLE IF NOT EXISTS user_bot_logs (" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TEXT NOT NULL, level TEXT NOT NULL, " +
			"component TEXT NOT NULL, event TEXT NOT NULL, result TEXT NOT NULL, " +
			"correlation_id TEXT NOT NULL DEFAULT '', user_ref_masked TEXT NOT NULL DEFAULT '', " +
			"details_json TEXT NOT NULL DEFAULT '{}')",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_logs_recent ON user_bot_logs(id DESC)",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_logs_component ON user_bot_logs(component,level,id DESC)",
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("begin user-bot schema initialization: %w", err)
	}
	for _, statement := range schema {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			return nil, fmt.Errorf("initialize user-bot schema: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("commit user-bot schema: %w", err)
	}
	return store, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) UpsertUser(ctx context.Context, user User) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO user_bot_users(telegram_user_id,chat_id,username,first_name,access_state,created_at,last_seen_at) "+
			"VALUES(?,?,?,?, 'pending',?,?) ON CONFLICT(telegram_user_id) DO UPDATE SET "+
			"chat_id=excluded.chat_id,"+
			"username=CASE WHEN excluded.username<>'' THEN excluded.username ELSE user_bot_users.username END,"+
			"first_name=CASE WHEN excluded.first_name<>'' THEN excluded.first_name ELSE user_bot_users.first_name END,"+
			"last_seen_at=excluded.last_seen_at",
		user.TelegramUserID, user.ChatID, truncateUserValue(strings.TrimSpace(user.Username), 64),
		truncateUserValue(strings.TrimSpace(user.FirstName), 128), now, now,
	)
	if err != nil {
		return fmt.Errorf("upsert user-bot user: %w", err)
	}
	return nil
}

func (s *Store) RecordMembership(ctx context.Context, userID int64, channel, status string, member bool, validUntil float64, errorCode int) error {
	checkedAt := time.Now().UTC().Format(time.RFC3339Nano)
	var code any
	if errorCode != 0 {
		code = errorCode
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO user_bot_memberships(telegram_user_id,channel_id,member_status,is_member,checked_at,valid_until,last_error_code) "+
			"VALUES(?,?,?,?,?,?,?) ON CONFLICT(telegram_user_id) DO UPDATE SET "+
			"channel_id=excluded.channel_id,member_status=excluded.member_status,is_member=excluded.is_member,"+
			"checked_at=excluded.checked_at,valid_until=excluded.valid_until,last_error_code=excluded.last_error_code",
		userID, channel, status, boolInt(member), checkedAt, validUntil, code,
	)
	if err != nil {
		return fmt.Errorf("record user-bot membership: %w", err)
	}
	accessState := "pending"
	if member {
		accessState = "active"
	}
	if _, err := s.db.ExecContext(ctx,
		"UPDATE user_bot_users SET access_state=? WHERE telegram_user_id=?",
		accessState, userID,
	); err != nil {
		return fmt.Errorf("update user-bot access state: %w", err)
	}
	return nil
}

func (s *Store) HasValidMembership(ctx context.Context, userID int64, channel string, now float64) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		"SELECT 1 FROM user_bot_memberships WHERE telegram_user_id=? AND channel_id=? AND is_member=1 AND valid_until>? LIMIT 1",
		userID, channel, now,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check user-bot membership cache: %w", err)
	}
	return true, nil
}

func (s *Store) SetUserState(ctx context.Context, userID int64, key, value string) error {
	if key == "" {
		return errors.New("user state key is required")
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO user_bot_user_state(telegram_user_id,key,value,updated_at) VALUES(?,?,?,?) "+
			"ON CONFLICT(telegram_user_id,key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at",
		userID, key, value, time.Now().UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("save user-bot state: %w", err)
	}
	return nil
}

func (s *Store) UserState(ctx context.Context, userID int64, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx,
		"SELECT value FROM user_bot_user_state WHERE telegram_user_id=? AND key=?",
		userID, key,
	).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read user-bot state: %w", err)
	}
	return value, true, nil
}

func (s *Store) ClearUserState(ctx context.Context, userID int64, key string) error {
	_, err := s.db.ExecContext(ctx,
		"DELETE FROM user_bot_user_state WHERE telegram_user_id=? AND key=?",
		userID, key,
	)
	if err != nil {
		return fmt.Errorf("clear user-bot state: %w", err)
	}
	return nil
}

func (s *Store) AddSymbol(ctx context.Context, userID int64, symbol Symbol) (bool, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx,
		"INSERT OR IGNORE INTO user_bot_symbols(telegram_user_id,ins_code,symbol,name,flow,added_at) VALUES(?,?,?,?,?,?)",
		userID, strings.TrimSpace(symbol.InsCode), truncateUserValue(strings.TrimSpace(symbol.Symbol), 64),
		truncateUserValue(strings.TrimSpace(symbol.Name), 256), truncateUserValue(strings.TrimSpace(symbol.Flow), 128), now,
	)
	if err != nil {
		return false, fmt.Errorf("add user-bot symbol: %w", err)
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

func (s *Store) RemoveSymbol(ctx context.Context, userID int64, insCode string) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		"DELETE FROM user_bot_symbols WHERE telegram_user_id=? AND ins_code=?",
		userID, strings.TrimSpace(insCode),
	)
	if err != nil {
		return false, fmt.Errorf("remove user-bot symbol: %w", err)
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

func (s *Store) UserSymbols(ctx context.Context, userID int64) ([]Symbol, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT ins_code,symbol,name,flow,added_at FROM user_bot_symbols WHERE telegram_user_id=? ORDER BY symbol COLLATE NOCASE",
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("read user-bot symbols: %w", err)
	}
	defer rows.Close()
	items := make([]Symbol, 0)
	for rows.Next() {
		var item Symbol
		if err := rows.Scan(&item.InsCode, &item.Symbol, &item.Name, &item.Flow, &item.AddedAt); err != nil {
			return nil, fmt.Errorf("scan user-bot symbol: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) SubscribedSymbols(ctx context.Context) ([]Symbol, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT ins_code,MIN(symbol) AS symbol,MIN(name) AS name FROM user_bot_symbols "+
			"GROUP BY ins_code ORDER BY symbol COLLATE NOCASE",
	)
	if err != nil {
		return nil, fmt.Errorf("read user-bot subscribed symbols: %w", err)
	}
	defer rows.Close()
	items := make([]Symbol, 0)
	for rows.Next() {
		var item Symbol
		if err := rows.Scan(&item.InsCode, &item.Symbol, &item.Name); err != nil {
			return nil, fmt.Errorf("scan user-bot subscribed symbol: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetGlobalState(ctx context.Context, key string, destination any) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM user_bot_state WHERE key=?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read user-bot global state: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), destination); err != nil {
		return true, fmt.Errorf("decode user-bot global state %q: %w", key, err)
	}
	return true, nil
}

func (s *Store) SetGlobalState(ctx context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode user-bot global state %q: %w", key, err)
	}
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO user_bot_state(key,value) VALUES(?,?) "+
			"ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, string(raw),
	)
	if err != nil {
		return fmt.Errorf("save user-bot global state %q: %w", key, err)
	}
	return nil
}

func (s *Store) ExistingMarketMessageIDs(ctx context.Context, source string, externalIDs []string) (map[string]struct{}, error) {
	if source != "tsetmc" && source != "codal" {
		return nil, errors.New("unsupported user-bot market message source")
	}
	values := make([]string, 0, len(externalIDs))
	seen := make(map[string]struct{}, len(externalIDs))
	for _, value := range externalIDs {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	existing := make(map[string]struct{})
	for offset := 0; offset < len(values); offset += 800 {
		end := minInt(offset+800, len(values))
		chunk := values[offset:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, source)
		for _, value := range chunk {
			args = append(args, value)
		}
		rows, err := s.db.QueryContext(ctx,
			"SELECT external_id FROM user_bot_messages WHERE source=? AND external_id IN ("+placeholders+")",
			args...,
		)
		if err != nil {
			return nil, fmt.Errorf("query existing user-bot market message IDs: %w", err)
		}
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan existing user-bot market message ID: %w", err)
			}
			existing[value] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return existing, nil
}

func (s *Store) EnqueueMarketMessage(ctx context.Context, message MarketMessage) (bool, int, error) {
	return s.EnqueueMarketMessageAt(ctx, message, time.Now())
}

func (s *Store) EnqueueMarketMessageAt(ctx context.Context, message MarketMessage, now time.Time) (bool, int, error) {
	if message.Source != "tsetmc" && message.Source != "codal" {
		return false, 0, errors.New("unsupported user-bot market message source")
	}
	message.ExternalID = strings.TrimSpace(message.ExternalID)
	if message.ExternalID == "" || strings.TrimSpace(message.InsCode) == "" {
		return false, 0, errors.New("user-bot market message identity is required")
	}
	now = now.UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, fmt.Errorf("begin user-bot market message enqueue: %w", err)
	}
	defer tx.Rollback()

	var published any
	var eventEpoch float64
	if message.PublishedEpoch != nil {
		eventEpoch = *message.PublishedEpoch
		published = eventEpoch
	}
	messageTitle := truncateUserValue(message.Title, 1000)
	messageBody := truncateUserValue(message.Body, 3000)

	if message.Source == "tsetmc" && message.PublishedEpoch != nil {
		// TSETMC may reissue the same notice with a different external ID.
		// Treat matching instrument + near-identical publication second +
		// normalized title/body as the durable content identity.
		rows, err := tx.QueryContext(ctx,
			"SELECT title,body FROM user_bot_messages "+
				"WHERE source='tsetmc' AND ins_code=? AND published_epoch BETWEEN ? AND ?",
			message.InsCode, eventEpoch-2, eventEpoch+2,
		)
		if err != nil {
			return false, 0, fmt.Errorf("find possible reissued TSETMC notice: %w", err)
		}
		normalizedTitle := normalizeTSETMCContent(messageTitle)
		normalizedBody := normalizeTSETMCContent(messageBody)
		duplicate := false
		for rows.Next() {
			var existingTitle, existingBody string
			if err := rows.Scan(&existingTitle, &existingBody); err != nil {
				_ = rows.Close()
				return false, 0, fmt.Errorf("scan possible reissued TSETMC notice: %w", err)
			}
			if normalizeTSETMCContent(existingTitle) == normalizedTitle &&
				normalizeTSETMCContent(existingBody) == normalizedBody {
				duplicate = true
				break
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return false, 0, fmt.Errorf("iterate possible reissued TSETMC notices: %w", err)
		}
		if err := rows.Close(); err != nil {
			return false, 0, fmt.Errorf("close possible reissued TSETMC notices: %w", err)
		}
		if duplicate {
			if err := tx.Commit(); err != nil {
				return false, 0, fmt.Errorf("commit duplicate TSETMC notice check: %w", err)
			}
			return false, 0, nil
		}
	}

	inserted, err := tx.ExecContext(ctx,
		"INSERT OR IGNORE INTO user_bot_messages("+
			"source,external_id,ins_code,symbol,title,body,published_at,url,published_epoch,created_at) "+
			"VALUES(?,?,?,?,?,?,?,?,?,?)",
		message.Source, message.ExternalID, message.InsCode,
		truncateUserValue(message.Symbol, 64), messageTitle,
		messageBody, truncateUserValue(message.PublishedAt, 64),
		truncateUserValue(message.URL, 1000), published, now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return false, 0, fmt.Errorf("insert user-bot market message: %w", err)
	}
	affected, err := inserted.RowsAffected()
	if err != nil {
		return false, 0, fmt.Errorf("inspect user-bot market message insert: %w", err)
	}
	if affected != 1 {
		if err := tx.Commit(); err != nil {
			return false, 0, fmt.Errorf("commit duplicate user-bot market message: %w", err)
		}
		return false, 0, nil
	}

	nowEpoch := float64(now.UnixNano()) / float64(time.Second)
	if message.PublishedEpoch == nil ||
		eventEpoch < nowEpoch-maxUserBotNotificationAge.Seconds() ||
		eventEpoch > nowEpoch+300 {
		if err := tx.Commit(); err != nil {
			return false, 0, fmt.Errorf("commit stale user-bot market message: %w", err)
		}
		return true, 0, nil
	}

	type subscriber struct {
		userID    int64
		createdAt string
		addedAt   string
	}
	subscribers := make([]subscriber, 0)
	if message.Source == "tsetmc" {
		rows, err := tx.QueryContext(ctx,
			"SELECT s.telegram_user_id,s.added_at,u.created_at "+
				"FROM user_bot_symbols s JOIN user_bot_users u ON u.telegram_user_id=s.telegram_user_id "+
				"WHERE s.ins_code=?",
			message.InsCode,
		)
		if err != nil {
			return false, 0, fmt.Errorf("find TSETMC message subscribers: %w", err)
		}
		for rows.Next() {
			var item subscriber
			if err := rows.Scan(&item.userID, &item.addedAt, &item.createdAt); err != nil {
				_ = rows.Close()
				return false, 0, fmt.Errorf("scan TSETMC message subscriber: %w", err)
			}
			subscribers = append(subscribers, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return false, 0, err
		}
		_ = rows.Close()
	} else {
		rows, err := tx.QueryContext(ctx,
			"SELECT s.telegram_user_id,s.symbol,s.added_at,u.created_at "+
				"FROM user_bot_symbols s JOIN user_bot_users u ON u.telegram_user_id=s.telegram_user_id",
		)
		if err != nil {
			return false, 0, fmt.Errorf("find Codal message subscribers: %w", err)
		}
		symbolKey := normalizeUserBotSymbolKey(message.Symbol)
		type newestSubscription struct {
			subscriber
			symbol string
		}
		latest := make(map[int64]newestSubscription)
		for rows.Next() {
			var item newestSubscription
			if err := rows.Scan(&item.userID, &item.symbol, &item.addedAt, &item.createdAt); err != nil {
				_ = rows.Close()
				return false, 0, fmt.Errorf("scan Codal message subscriber: %w", err)
			}
			if normalizeUserBotSymbolKey(item.symbol) != symbolKey {
				continue
			}
			current, exists := latest[item.userID]
			if !exists || item.addedAt > current.addedAt {
				latest[item.userID] = item
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return false, 0, err
		}
		_ = rows.Close()
		for _, item := range latest {
			subscribers = append(subscribers, item.subscriber)
		}
	}

	queued := 0
	for _, item := range subscribers {
		createdAt, createdOK := parseUserBotStoreTime(item.createdAt)
		addedAt, addedOK := parseUserBotStoreTime(item.addedAt)
		if !createdOK || !addedOK {
			continue
		}
		eligibleAfter := createdAt
		if addedAt.After(eligibleAfter) {
			eligibleAfter = addedAt
		}
		eligibleEpoch := float64(eligibleAfter.UnixNano()) / float64(time.Second)
		if eventEpoch < eligibleEpoch {
			continue
		}
		result, err := tx.ExecContext(ctx,
			"INSERT OR IGNORE INTO user_bot_deliveries(message_id,telegram_user_id,status,eligible_after) "+
				"VALUES((SELECT id FROM user_bot_messages WHERE source=? AND external_id=?),?,'pending',?)",
			message.Source, message.ExternalID, item.userID, eligibleEpoch,
		)
		if err != nil {
			return false, 0, fmt.Errorf("queue user-bot market notification: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return false, 0, err
		}
		queued += int(count)
	}
	if err := tx.Commit(); err != nil {
		return false, 0, fmt.Errorf("commit user-bot market notification queue: %w", err)
	}
	return true, queued, nil
}

func parseUserBotStoreTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func normalizeUserBotSymbolKey(value string) string {
	value = strings.NewReplacer(
		"ي", "ی", "ى", "ی", "ك", "ک", "\u200c", "", "\u200d", "",
	).Replace(value)
	return strings.ToLower(strings.Join(strings.Fields(value), ""))
}

type PendingDelivery struct {
	DeliveryID     int64
	Attempts       int
	TelegramUserID int64
	ChatID         int64
	Username       string
	FirstName      string
	Source         string
	InsCode        string
	Symbol         string
	Title          string
	Body           string
	PublishedAt    string
	URL            string
}

type DeliveryCounts struct {
	Sent        int
	Failed      int
	Pending     int
	TodaySent   int
	TodayFailed int
}

type DeliveryStatistics struct {
	Timezone   string
	Categories map[string]DeliveryCounts
	Total      DeliveryCounts
}

func (s *Store) GetPendingDeliveries(ctx context.Context, limit int, now time.Time) ([]PendingDelivery, error) {
	if limit < 1 {
		limit = 10
	}
	if limit > 200 {
		limit = 200
	}
	timestamp := float64(now.UnixNano()) / float64(time.Second)
	rows, err := s.db.QueryContext(ctx,
		"SELECT d.id,d.attempts,d.telegram_user_id,u.chat_id,u.username,u.first_name,"+
			"m.source,m.ins_code,m.symbol,m.title,m.body,m.published_at,m.url "+
			"FROM user_bot_deliveries d "+
			"JOIN user_bot_users u ON u.telegram_user_id=d.telegram_user_id "+
			"JOIN user_bot_messages m ON m.id=d.message_id "+
			"WHERE d.status='pending' AND d.next_attempt<=? AND d.eligible_after>0 "+
			"AND m.published_epoch IS NOT NULL AND m.published_epoch>=d.eligible_after "+
			"AND m.published_epoch>=? ORDER BY d.id LIMIT ?",
		timestamp, timestamp-maxUserBotNotificationAge.Seconds(), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query pending user-bot deliveries: %w", err)
	}
	defer rows.Close()
	result := make([]PendingDelivery, 0, limit)
	for rows.Next() {
		var item PendingDelivery
		if err := rows.Scan(
			&item.DeliveryID, &item.Attempts, &item.TelegramUserID, &item.ChatID,
			&item.Username, &item.FirstName, &item.Source, &item.InsCode,
			&item.Symbol, &item.Title, &item.Body, &item.PublishedAt, &item.URL,
		); err != nil {
			return nil, fmt.Errorf("scan pending user-bot delivery: %w", err)
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending user-bot deliveries: %w", err)
	}
	return result, nil
}

func (s *Store) ExpireStaleDeliveries(ctx context.Context, now time.Time) (int, error) {
	timestamp := float64(now.UnixNano()) / float64(time.Second)
	cutoff := timestamp - maxUserBotNotificationAge.Seconds()
	result, err := s.db.ExecContext(ctx,
		"UPDATE user_bot_deliveries SET status='skipped',attempts=attempts+1,"+
			"last_error='Notification expired or predates this user subscription.' "+
			"WHERE status='pending' AND (eligible_after<=0 OR NOT EXISTS ("+
			"SELECT 1 FROM user_bot_messages m WHERE m.id=user_bot_deliveries.message_id "+
			"AND m.published_epoch IS NOT NULL "+
			"AND m.published_epoch>=user_bot_deliveries.eligible_after "+
			"AND m.published_epoch>=? AND m.published_epoch<=?))",
		cutoff, timestamp+300,
	)
	if err != nil {
		return 0, fmt.Errorf("expire stale user-bot deliveries: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read expired user-bot delivery count: %w", err)
	}
	return int(count), nil
}

func (s *Store) MarkDeliverySent(ctx context.Context, deliveryID int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE user_bot_deliveries SET status='sent',attempts=attempts+1,last_error='',sent_at=? "+
			"WHERE id=? AND status='pending'",
		now.UTC().Format(time.RFC3339Nano), deliveryID,
	)
	if err != nil {
		return fmt.Errorf("mark user-bot delivery sent: %w", err)
	}
	return nil
}

func (s *Store) RetryDelivery(ctx context.Context, deliveryID int64, errorText string, delay time.Duration, maxAttempts int, now time.Time) (string, int, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	if delay < time.Second {
		delay = time.Second
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, fmt.Errorf("begin user-bot delivery retry: %w", err)
	}
	defer tx.Rollback()
	var attempts int
	err = tx.QueryRowContext(ctx,
		"SELECT attempts FROM user_bot_deliveries WHERE id=? AND status='pending'", deliveryID,
	).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return "missing", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("read user-bot delivery attempts: %w", err)
	}
	attempts++
	status := "pending"
	failedAt := ""
	if attempts >= maxAttempts {
		status = "failed"
		failedAt = now.UTC().Format(time.RFC3339Nano)
	}
	_, err = tx.ExecContext(ctx,
		"UPDATE user_bot_deliveries SET status=?,attempts=?,next_attempt=?,last_error=?,"+
			"failed_at=CASE WHEN ?='failed' THEN ? ELSE failed_at END WHERE id=? AND status='pending'",
		status, attempts, float64(now.Add(delay).UnixNano())/float64(time.Second),
		truncateUserValue(errorText, 500), status, failedAt, deliveryID,
	)
	if err != nil {
		return "", 0, fmt.Errorf("update user-bot delivery retry: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", 0, fmt.Errorf("commit user-bot delivery retry: %w", err)
	}
	return status, attempts, nil
}

func (s *Store) MarkDeliverySkipped(ctx context.Context, deliveryID int64, reason string) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE user_bot_deliveries SET status='skipped',attempts=attempts+1,last_error=? "+
			"WHERE id=? AND status='pending'",
		truncateUserValue(reason, 500), deliveryID,
	)
	if err != nil {
		return fmt.Errorf("mark user-bot delivery skipped: %w", err)
	}
	return nil
}

func (s *Store) RecordBotSend(ctx context.Context, status, errorType string, now time.Time) error {
	if status != "sent" && status != "failed" {
		return errors.New("invalid user-bot send status")
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO user_bot_bot_sends(status,occurred_at,error_type) VALUES(?,?,?)",
		status, now.UTC().Format(time.RFC3339Nano), truncateUserValue(errorType, 80),
	)
	if err != nil {
		return fmt.Errorf("record user-bot send statistic: %w", err)
	}
	return nil
}

func emptyDeliveryCounts() DeliveryCounts { return DeliveryCounts{} }

func addDeliveryCounts(total *DeliveryCounts, value DeliveryCounts) {
	total.Sent += value.Sent
	total.Failed += value.Failed
	total.Pending += value.Pending
	total.TodaySent += value.TodaySent
	total.TodayFailed += value.TodayFailed
}

func (s *Store) GetDeliveryStatistics(ctx context.Context, now time.Time) (DeliveryStatistics, error) {
	location, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		location = time.FixedZone("Asia/Tehran", 3*3600+30*60)
	}
	localNow := now.In(location)
	y, m, d := localNow.Date()
	todayStart := time.Date(y, m, d, 0, 0, 0, 0, location).UTC().Format(time.RFC3339Nano)
	categories := map[string]DeliveryCounts{
		"codal":        emptyDeliveryCounts(),
		"tsetmc":       emptyDeliveryCounts(),
		"tsetmc_state": emptyDeliveryCounts(),
		"bot":          emptyDeliveryCounts(),
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT CASE WHEN m.source='tsetmc' AND m.external_id LIKE 'state-change:%' "+
			"THEN 'tsetmc_state' ELSE m.source END AS source,"+
			"COALESCE(SUM(CASE WHEN d.status='sent' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN d.status='failed' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN d.status='pending' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN d.status='sent' AND d.sent_at>=? THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN d.status='failed' AND d.failed_at>=? THEN 1 ELSE 0 END),0) "+
			"FROM user_bot_deliveries d JOIN user_bot_messages m ON m.id=d.message_id "+
			"GROUP BY CASE WHEN m.source='tsetmc' AND m.external_id LIKE 'state-change:%' "+
			"THEN 'tsetmc_state' ELSE m.source END",
		todayStart, todayStart,
	)
	if err != nil {
		return DeliveryStatistics{}, fmt.Errorf("query user-bot delivery statistics: %w", err)
	}
	for rows.Next() {
		var key string
		var value DeliveryCounts
		if err := rows.Scan(&key, &value.Sent, &value.Failed, &value.Pending, &value.TodaySent, &value.TodayFailed); err != nil {
			_ = rows.Close()
			return DeliveryStatistics{}, fmt.Errorf("scan user-bot delivery statistics: %w", err)
		}
		if _, ok := categories[key]; ok {
			categories[key] = value
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return DeliveryStatistics{}, err
	}
	if err := rows.Close(); err != nil {
		return DeliveryStatistics{}, err
	}

	var bot DeliveryCounts
	err = s.db.QueryRowContext(ctx,
		"SELECT COALESCE(SUM(CASE WHEN status='sent' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN status='sent' AND occurred_at>=? THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN status='failed' AND occurred_at>=? THEN 1 ELSE 0 END),0) "+
			"FROM user_bot_bot_sends", todayStart, todayStart,
	).Scan(&bot.Sent, &bot.Failed, &bot.TodaySent, &bot.TodayFailed)
	if err != nil {
		return DeliveryStatistics{}, fmt.Errorf("query user-bot message statistics: %w", err)
	}
	categories["bot"] = bot
	var total DeliveryCounts
	for _, value := range categories {
		addDeliveryCounts(&total, value)
	}
	return DeliveryStatistics{Timezone: "Asia/Tehran", Categories: categories, Total: total}, nil
}

func (s *Store) CacheSymbolCandidates(ctx context.Context, userID int64, items []SymbolCandidate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin symbol candidate cache: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM user_bot_symbol_candidates WHERE telegram_user_id=? AND expires_at<=?",
		userID, float64(time.Now().Unix()),
	); err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, item := range items {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO user_bot_symbol_candidates(telegram_user_id,ins_code,symbol,name,flow,expires_at) VALUES(?,?,?,?,?,?) "+
				"ON CONFLICT(telegram_user_id,ins_code) DO UPDATE SET "+
				"symbol=excluded.symbol,name=excluded.name,flow=excluded.flow,expires_at=excluded.expires_at",
			userID, item.InsCode, truncateUserValue(item.Symbol, 64),
			truncateUserValue(item.Name, 256), truncateUserValue(item.Flow, 128), item.ExpiresAt,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("cache user-bot symbol candidate: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit symbol candidate cache: %w", err)
	}
	return nil
}

func (s *Store) SymbolCandidate(ctx context.Context, userID int64, insCode string, now float64) (SymbolCandidate, bool, error) {
	var item SymbolCandidate
	err := s.db.QueryRowContext(ctx,
		"SELECT ins_code,symbol,name,flow,expires_at FROM user_bot_symbol_candidates "+
			"WHERE telegram_user_id=? AND ins_code=? AND expires_at>?",
		userID, insCode, now,
	).Scan(&item.InsCode, &item.Symbol, &item.Name, &item.Flow, &item.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SymbolCandidate{}, false, nil
	}
	if err != nil {
		return SymbolCandidate{}, false, fmt.Errorf("read user-bot symbol candidate: %w", err)
	}
	return item, true, nil
}

func (s *Store) IsUpdateProcessed(ctx context.Context, updateID int64) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		"SELECT 1 FROM user_bot_updates WHERE update_id=?",
		updateID,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check processed Telegram update: %w", err)
	}
	return true, nil
}

func (s *Store) RecordUpdate(ctx context.Context, updateID int64) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT OR IGNORE INTO user_bot_updates(update_id,processed_at) VALUES(?,?)",
		updateID, time.Now().UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("record processed Telegram update: %w", err)
	}
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func truncateUserValue(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
