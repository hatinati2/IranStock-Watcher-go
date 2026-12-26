package userbot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type PendingManualBroadcastDelivery struct {
	DeliveryID     int64
	BroadcastID    int64
	TelegramUserID int64
	ChatID         int64
	Attempts       int
	Message        string
}

type ManualBroadcastRecord struct {
	ID           int64
	Message      string
	TargetCount  int
	Status       string
	CreatedAt    string
	CompletedAt  string
	SentCount    int
	FailedCount  int
	PendingCount int
}

type ManualBroadcastOverview struct {
	Available       bool
	UnverifiedCount int
	Broadcasts      []ManualBroadcastRecord
	Active          bool
}

type UserBotAdminOverview struct {
	Statistics      DeliveryStatistics
	ManualBroadcast ManualBroadcastOverview
}

func emptyUserBotDeliveryStatistics() DeliveryStatistics {
	return DeliveryStatistics{
		Timezone: "Asia/Tehran",
		Categories: map[string]DeliveryCounts{
			"codal":        {},
			"tsetmc":       {},
			"tsetmc_state": {},
			"bot":          {},
		},
	}
}

func emptyManualBroadcastOverview(available bool) ManualBroadcastOverview {
	return ManualBroadcastOverview{
		Available:  available,
		Broadcasts: []ManualBroadcastRecord{},
	}
}

func (s *Store) CountUnverifiedUsers(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_users u "+
			"LEFT JOIN user_bot_memberships m ON m.telegram_user_id=u.telegram_user_id "+
			"WHERE COALESCE(m.is_member,0)=0 AND u.access_state<>'blocked'",
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count unverified user-bot recipients: %w", err)
	}
	return count, nil
}

func (s *Store) CreateManualUnverifiedBroadcast(ctx context.Context, message string, now time.Time) (int64, int, error) {
	text := strings.TrimSpace(message)
	if text == "" {
		return 0, 0, errors.New("متن پیام خالی است.")
	}
	if utf8.RuneCountInString(text) > 4096 {
		return 0, 0, errors.New("متن پیام نباید بیشتر از ۴۰۹۶ نویسه باشد.")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("begin manual user-bot broadcast: %w", err)
	}
	defer tx.Rollback()

	var activeID int64
	err = tx.QueryRowContext(ctx,
		"SELECT id FROM user_bot_manual_broadcasts WHERE status IN ('queued','sending') LIMIT 1",
	).Scan(&activeID)
	if err == nil {
		return 0, 0, errors.New("یک ارسال دستی هنوز در صف یا در حال اجراست؛ ابتدا نتیجه آن را بررسی کن.")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, fmt.Errorf("check active manual user-bot broadcast: %w", err)
	}

	var targetCount int
	err = tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM user_bot_users u "+
			"LEFT JOIN user_bot_memberships m ON m.telegram_user_id=u.telegram_user_id "+
			"WHERE COALESCE(m.is_member,0)=0 AND u.access_state<>'blocked'",
	).Scan(&targetCount)
	if err != nil {
		return 0, 0, fmt.Errorf("count manual user-bot broadcast recipients: %w", err)
	}
	if targetCount <= 0 {
		return 0, 0, nil
	}

	createdAt := now.UTC().Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx,
		"INSERT INTO user_bot_manual_broadcasts(message,target,status,target_count,created_at) "+
			"VALUES(?,'unverified_membership','queued',?,?)",
		text, targetCount, createdAt,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique constraint") {
			return 0, 0, errors.New("یک ارسال دستی هنوز در صف یا در حال اجراست؛ ابتدا نتیجه آن را بررسی کن.")
		}
		return 0, 0, fmt.Errorf("create manual user-bot broadcast: %w", err)
	}
	broadcastID, err := result.LastInsertId()
	if err != nil {
		return 0, 0, fmt.Errorf("read manual user-bot broadcast ID: %w", err)
	}

	inserted, err := tx.ExecContext(ctx,
		"INSERT INTO user_bot_manual_broadcast_deliveries(broadcast_id,telegram_user_id,chat_id,status) "+
			"SELECT ?,u.telegram_user_id,u.chat_id,'pending' FROM user_bot_users u "+
			"LEFT JOIN user_bot_memberships m ON m.telegram_user_id=u.telegram_user_id "+
			"WHERE COALESCE(m.is_member,0)=0 AND u.access_state<>'blocked' "+
			"ORDER BY u.telegram_user_id",
		broadcastID,
	)
	if err != nil {
		return 0, 0, fmt.Errorf("queue manual user-bot broadcast recipients: %w", err)
	}
	insertedCount, err := inserted.RowsAffected()
	if err != nil {
		return 0, 0, fmt.Errorf("read manual user-bot broadcast recipient count: %w", err)
	}
	if int(insertedCount) != targetCount {
		return 0, 0, errors.New("فهرست گیرندگان هنگام ثبت ارسال تغییر کرد؛ دوباره تلاش کن.")
	}
	if err := tx.Commit(); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique constraint") {
			return 0, 0, errors.New("یک ارسال دستی هنوز در صف یا در حال اجراست؛ ابتدا نتیجه آن را بررسی کن.")
		}
		return 0, 0, fmt.Errorf("commit manual user-bot broadcast: %w", err)
	}
	return broadcastID, targetCount, nil
}

func (s *Store) GetPendingManualBroadcastDeliveries(ctx context.Context, limit int, now time.Time) ([]PendingManualBroadcastDelivery, error) {
	if limit < 1 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT d.id,d.broadcast_id,d.telegram_user_id,d.chat_id,d.attempts,b.message "+
			"FROM user_bot_manual_broadcast_deliveries d "+
			"JOIN user_bot_manual_broadcasts b ON b.id=d.broadcast_id "+
			"WHERE d.status='pending' AND d.next_attempt<=? AND b.status IN ('queued','sending') "+
			"ORDER BY d.id LIMIT ?",
		float64(now.UnixNano())/float64(time.Second), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query pending manual user-bot broadcasts: %w", err)
	}
	defer rows.Close()
	result := make([]PendingManualBroadcastDelivery, 0, limit)
	for rows.Next() {
		var item PendingManualBroadcastDelivery
		if err := rows.Scan(
			&item.DeliveryID, &item.BroadcastID, &item.TelegramUserID,
			&item.ChatID, &item.Attempts, &item.Message,
		); err != nil {
			return nil, fmt.Errorf("scan pending manual user-bot broadcast: %w", err)
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending manual user-bot broadcasts: %w", err)
	}
	return result, nil
}

func refreshManualBroadcastStatus(ctx context.Context, tx *sql.Tx, broadcastID int64, now time.Time) error {
	var pending, failed int
	err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0) "+
			"FROM user_bot_manual_broadcast_deliveries WHERE broadcast_id=?",
		broadcastID,
	).Scan(&pending, &failed)
	if err != nil {
		return fmt.Errorf("count manual user-bot broadcast results: %w", err)
	}
	if pending > 0 {
		_, err = tx.ExecContext(ctx,
			"UPDATE user_bot_manual_broadcasts SET status='sending',completed_at='' WHERE id=?",
			broadcastID,
		)
	} else {
		status := "completed"
		if failed > 0 {
			status = "completed_with_errors"
		}
		_, err = tx.ExecContext(ctx,
			"UPDATE user_bot_manual_broadcasts SET status=?,completed_at=? WHERE id=?",
			status, now.UTC().Format(time.RFC3339Nano), broadcastID,
		)
	}
	if err != nil {
		return fmt.Errorf("update manual user-bot broadcast status: %w", err)
	}
	return nil
}

func (s *Store) MarkManualBroadcastDeliverySent(ctx context.Context, deliveryID int64, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin manual broadcast sent update: %w", err)
	}
	defer tx.Rollback()
	var broadcastID int64
	err = tx.QueryRowContext(ctx,
		"SELECT broadcast_id FROM user_bot_manual_broadcast_deliveries WHERE id=? AND status='pending'",
		deliveryID,
	).Scan(&broadcastID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read manual broadcast delivery: %w", err)
	}
	result, err := tx.ExecContext(ctx,
		"UPDATE user_bot_manual_broadcast_deliveries "+
			"SET status='sent',attempts=attempts+1,last_error='',sent_at=? "+
			"WHERE id=? AND status='pending'",
		now.UTC().Format(time.RFC3339Nano), deliveryID,
	)
	if err != nil {
		return false, fmt.Errorf("mark manual broadcast delivery sent: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read manual broadcast sent result: %w", err)
	}
	if changed == 1 {
		if err := refreshManualBroadcastStatus(ctx, tx, broadcastID, now); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit manual broadcast sent update: %w", err)
	}
	return changed == 1, nil
}

func (s *Store) RetryManualBroadcastDelivery(ctx context.Context, deliveryID int64, errorText string, delay time.Duration, maxAttempts int, now time.Time) (string, int, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	if delay < time.Second {
		delay = time.Second
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, fmt.Errorf("begin manual broadcast retry: %w", err)
	}
	defer tx.Rollback()
	var broadcastID int64
	var attempts int
	err = tx.QueryRowContext(ctx,
		"SELECT broadcast_id,attempts FROM user_bot_manual_broadcast_deliveries WHERE id=? AND status='pending'",
		deliveryID,
	).Scan(&broadcastID, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return "missing", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("read manual broadcast retry state: %w", err)
	}
	attempts++
	status := "pending"
	if attempts >= maxAttempts {
		status = "failed"
	}
	_, err = tx.ExecContext(ctx,
		"UPDATE user_bot_manual_broadcast_deliveries SET status=?,attempts=?,next_attempt=?,last_error=? "+
			"WHERE id=? AND status='pending'",
		status, attempts,
		float64(now.Add(delay).UnixNano())/float64(time.Second),
		truncateUserValue(errorText, 500), deliveryID,
	)
	if err != nil {
		return "", 0, fmt.Errorf("update manual broadcast retry: %w", err)
	}
	if err := refreshManualBroadcastStatus(ctx, tx, broadcastID, now); err != nil {
		return "", 0, err
	}
	if err := tx.Commit(); err != nil {
		return "", 0, fmt.Errorf("commit manual broadcast retry: %w", err)
	}
	return status, attempts, nil
}

func (s *Store) GetManualBroadcastOverview(ctx context.Context, limit int) (ManualBroadcastOverview, error) {
	if limit < 1 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}
	overview := emptyManualBroadcastOverview(true)
	count, err := s.CountUnverifiedUsers(ctx)
	if err != nil {
		return overview, err
	}
	overview.UnverifiedCount = count
	var active int
	if err := s.db.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM user_bot_manual_broadcasts WHERE status IN ('queued','sending'))",
	).Scan(&active); err != nil {
		return overview, fmt.Errorf("read active manual user-bot broadcast state: %w", err)
	}
	overview.Active = active != 0
	rows, err := s.db.QueryContext(ctx,
		"SELECT b.id,b.message,b.target_count,b.status,b.created_at,b.completed_at,"+
			"COALESCE(SUM(CASE WHEN d.status='sent' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN d.status='failed' THEN 1 ELSE 0 END),0),"+
			"COALESCE(SUM(CASE WHEN d.status='pending' THEN 1 ELSE 0 END),0) "+
			"FROM user_bot_manual_broadcasts b "+
			"LEFT JOIN user_bot_manual_broadcast_deliveries d ON d.broadcast_id=b.id "+
			"GROUP BY b.id ORDER BY b.id DESC LIMIT ?",
		limit,
	)
	if err != nil {
		return overview, fmt.Errorf("query manual user-bot broadcast overview: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item ManualBroadcastRecord
		if err := rows.Scan(
			&item.ID, &item.Message, &item.TargetCount, &item.Status,
			&item.CreatedAt, &item.CompletedAt, &item.SentCount,
			&item.FailedCount, &item.PendingCount,
		); err != nil {
			return overview, fmt.Errorf("scan manual user-bot broadcast overview: %w", err)
		}
		overview.Broadcasts = append(overview.Broadcasts, item)
	}
	if err := rows.Err(); err != nil {
		return overview, fmt.Errorf("iterate manual user-bot broadcast overview: %w", err)
	}
	return overview, nil
}

func openExistingUserBotStore(ctx context.Context, path string) (*Store, error) {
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
	db, err := sql.Open("sqlite", absolute)
	if err != nil {
		return nil, fmt.Errorf("open existing user-bot database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure user-bot database reader: %w", err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure user-bot database reader: %w", err)
	}
	// Older independent user-bot databases gain this feature in place. These
	// CREATE IF NOT EXISTS statements do not touch market, subscription, or
	// manager tables and are also present in OpenStore for fresh installations.
	for _, statement := range []string{
		"CREATE TABLE IF NOT EXISTS user_bot_logs (" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TEXT NOT NULL, level TEXT NOT NULL, " +
			"component TEXT NOT NULL, event TEXT NOT NULL, result TEXT NOT NULL, " +
			"correlation_id TEXT NOT NULL DEFAULT '', user_ref_masked TEXT NOT NULL DEFAULT '', " +
			"details_json TEXT NOT NULL DEFAULT '{}')",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_logs_recent ON user_bot_logs(id DESC)",
		"CREATE INDEX IF NOT EXISTS idx_user_bot_logs_component ON user_bot_logs(component,level,id DESC)",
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
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("migrate independent user-bot manual broadcast schema: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (m *Manager) AdminOverview(ctx context.Context) (UserBotAdminOverview, error) {
	result := UserBotAdminOverview{
		Statistics:      emptyUserBotDeliveryStatistics(),
		ManualBroadcast: emptyManualBroadcastOverview(false),
	}
	path := m.defaultDBPath
	if config, err := m.Config(); err == nil && strings.TrimSpace(config.DatabasePath) != "" {
		path = strings.TrimSpace(config.DatabasePath)
	}
	store, err := openExistingUserBotStore(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	defer store.Close()
	result.Statistics, err = store.GetDeliveryStatistics(ctx, time.Now())
	if err != nil {
		return result, err
	}
	result.ManualBroadcast, err = store.GetManualBroadcastOverview(ctx, 5)
	if err != nil {
		return result, err
	}
	return result, nil
}

func (m *Manager) CreateManualUnverifiedBroadcast(ctx context.Context, message string) (int64, int, error) {
	m.mu.Lock()
	active := m.active
	m.mu.Unlock()
	if !active {
		return 0, 0, errors.New("برای ارسال دستی، ابتدا سرویس ربات کاربران را روشن کن.")
	}
	path := m.defaultDBPath
	if config, err := m.Config(); err == nil && strings.TrimSpace(config.DatabasePath) != "" {
		path = strings.TrimSpace(config.DatabasePath)
	}
	store, err := openExistingUserBotStore(ctx, path)
	if err != nil {
		return 0, 0, fmt.Errorf("open independent user-bot database: %w", err)
	}
	defer store.Close()
	return store.CreateManualUnverifiedBroadcast(ctx, message, time.Now())
}
