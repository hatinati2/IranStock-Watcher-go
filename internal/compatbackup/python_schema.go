package compatbackup

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
)

func createEmptyUserBotDB(path string) ([]byte, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	schema := []string{
		"PRAGMA foreign_keys=ON",
		"CREATE TABLE user_bot_users (telegram_user_id INTEGER PRIMARY KEY, chat_id INTEGER NOT NULL, username TEXT NOT NULL DEFAULT '', first_name TEXT NOT NULL DEFAULT '', access_state TEXT NOT NULL DEFAULT 'pending' CHECK(access_state IN ('pending','active','blocked')), created_at TEXT NOT NULL, last_seen_at TEXT NOT NULL)",
		"CREATE TABLE user_bot_memberships (telegram_user_id INTEGER PRIMARY KEY, channel_id TEXT NOT NULL, member_status TEXT NOT NULL DEFAULT 'unknown', is_member INTEGER NOT NULL DEFAULT 0 CHECK(is_member IN (0,1)), checked_at TEXT NOT NULL, valid_until REAL NOT NULL DEFAULT 0, last_error_code INTEGER, FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE TABLE user_bot_symbols (telegram_user_id INTEGER NOT NULL, ins_code TEXT NOT NULL, symbol TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', flow TEXT NOT NULL DEFAULT '', added_at TEXT NOT NULL, PRIMARY KEY(telegram_user_id,ins_code), FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE INDEX idx_user_bot_symbols_ins_code ON user_bot_symbols(ins_code)",
		"CREATE TABLE user_bot_symbol_candidates (telegram_user_id INTEGER NOT NULL, ins_code TEXT NOT NULL, symbol TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', flow TEXT NOT NULL DEFAULT '', expires_at REAL NOT NULL, PRIMARY KEY(telegram_user_id,ins_code), FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE TABLE user_bot_user_state (telegram_user_id INTEGER NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY(telegram_user_id,key), FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE TABLE user_bot_updates (update_id INTEGER PRIMARY KEY, processed_at TEXT NOT NULL)",
		"CREATE TABLE user_bot_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)",
		"CREATE TABLE user_bot_messages (id INTEGER PRIMARY KEY AUTOINCREMENT, source TEXT NOT NULL CHECK(source IN ('tsetmc','codal')), external_id TEXT NOT NULL, ins_code TEXT NOT NULL, symbol TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '', published_at TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '', published_epoch REAL, created_at TEXT NOT NULL, UNIQUE(source,external_id))",
		"CREATE TABLE user_bot_deliveries (id INTEGER PRIMARY KEY AUTOINCREMENT, message_id INTEGER NOT NULL, telegram_user_id INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','sent','failed','skipped')), attempts INTEGER NOT NULL DEFAULT 0, next_attempt REAL NOT NULL DEFAULT 0, eligible_after REAL NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', sent_at TEXT NOT NULL DEFAULT '', failed_at TEXT NOT NULL DEFAULT '', UNIQUE(message_id,telegram_user_id), FOREIGN KEY(message_id) REFERENCES user_bot_messages(id) ON DELETE CASCADE, FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE INDEX idx_user_bot_deliveries_pending ON user_bot_deliveries(status,next_attempt)",
		"CREATE INDEX idx_user_bot_deliveries_sent_at ON user_bot_deliveries(sent_at)",
		"CREATE TABLE user_bot_manual_broadcasts (id INTEGER PRIMARY KEY AUTOINCREMENT, message TEXT NOT NULL, target TEXT NOT NULL DEFAULT 'unverified_membership' CHECK(target='unverified_membership'), status TEXT NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','sending','completed','completed_with_errors')), target_count INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, completed_at TEXT NOT NULL DEFAULT '')",
		"CREATE TABLE user_bot_manual_broadcast_deliveries (id INTEGER PRIMARY KEY AUTOINCREMENT, broadcast_id INTEGER NOT NULL, telegram_user_id INTEGER NOT NULL, chat_id INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','sent','failed')), attempts INTEGER NOT NULL DEFAULT 0, next_attempt REAL NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', sent_at TEXT NOT NULL DEFAULT '', UNIQUE(broadcast_id,telegram_user_id), FOREIGN KEY(broadcast_id) REFERENCES user_bot_manual_broadcasts(id) ON DELETE CASCADE, FOREIGN KEY(telegram_user_id) REFERENCES user_bot_users(telegram_user_id) ON DELETE CASCADE)",
		"CREATE INDEX idx_user_bot_manual_delivery_pending ON user_bot_manual_broadcast_deliveries(status,next_attempt,id)",
		"CREATE INDEX idx_user_bot_manual_broadcasts_recent ON user_bot_manual_broadcasts(id DESC)",
		"CREATE TABLE user_bot_bot_sends (id INTEGER PRIMARY KEY AUTOINCREMENT, status TEXT NOT NULL CHECK(status IN ('sent','failed')), occurred_at TEXT NOT NULL, error_type TEXT NOT NULL DEFAULT '')",
		"CREATE INDEX idx_user_bot_bot_sends_time ON user_bot_bot_sends(occurred_at,status)",
		"CREATE TABLE user_bot_logs (id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TEXT NOT NULL, level TEXT NOT NULL, component TEXT NOT NULL, event TEXT NOT NULL, result TEXT NOT NULL, correlation_id TEXT NOT NULL DEFAULT '', user_ref_masked TEXT NOT NULL DEFAULT '', details_json TEXT NOT NULL DEFAULT '{}')",
		"CREATE INDEX idx_user_bot_logs_recent ON user_bot_logs(id DESC)",
		"CREATE INDEX idx_user_bot_logs_component ON user_bot_logs(component,level,id DESC)",
	}
	for _, statement := range schema {
		if _, err := db.Exec(statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("create Python-compatible empty user-bot schema: %w", err)
		}
	}
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		_ = db.Close()
		return nil, fmt.Errorf("empty Python-compatible user-bot database failed integrity check")
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
