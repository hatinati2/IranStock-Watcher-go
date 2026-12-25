package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Alert struct {
	ID          int64
	CreatedAt   string
	EventKey    string
	Severity    string
	Title       string
	Detail      string
	Status      string
	Attempts    int
	NextAttempt float64
	SentAt      string
	LastError   string
}

type AlertCounts struct {
	Pending int
	Sending int
	Failed  int
	Sent    int
	Latest  *Alert
}

// EnqueueAlert creates one durable alert-outbox record.
func (s *Store) EnqueueAlert(ctx context.Context, alert Alert, now time.Time) (int64, error) {
	alert.EventKey = strings.TrimSpace(alert.EventKey)
	alert.Severity = strings.ToUpper(strings.TrimSpace(alert.Severity))
	alert.Title = strings.TrimSpace(alert.Title)
	if alert.EventKey == "" || alert.Title == "" {
		return 0, errors.New("alert event key and title are required")
	}
	if alert.Severity == "" {
		alert.Severity = "ERROR"
	}
	if len(alert.EventKey) > 160 {
		alert.EventKey = alert.EventKey[:160]
	}
	if len(alert.Severity) > 16 {
		alert.Severity = alert.Severity[:16]
	}
	if len(alert.Title) > 180 {
		alert.Title = alert.Title[:180]
	}
	if len(alert.Detail) > 700 {
		alert.Detail = alert.Detail[:700]
	}
	createdAt := now.UTC().Format(time.RFC3339)
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO alert_outbox
		(created_at, event_key, severity, title, detail, status, attempts, next_attempt)
		VALUES(?, ?, ?, ?, ?, 'pending', 0, ?)`,
		createdAt, alert.EventKey, alert.Severity, alert.Title, alert.Detail, float64(now.Unix()))
	if err != nil {
		return 0, fmt.Errorf("enqueue alert: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("read enqueued alert ID: %w", err)
	}
	return id, nil
}

// ClaimDueAlerts leases a single alert. Expired sending leases are recoverable
// after process crashes in the same way as delivery queue records.
func (s *Store) ClaimDueAlerts(ctx context.Context, now time.Time, lease time.Duration) (*Alert, error) {
	if lease < 5*time.Second {
		lease = 60 * time.Second
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin alert claim: %w", err)
	}
	defer tx.Rollback()

	var alert Alert
	err = tx.QueryRowContext(ctx, `
		SELECT id, created_at, event_key, severity, title, detail, status,
		       attempts, next_attempt, COALESCE(sent_at, ''), COALESCE(last_error, '')
		FROM alert_outbox
		WHERE status IN ('pending', 'sending') AND next_attempt <= ?
		ORDER BY id
		LIMIT 1`, float64(now.Unix())).Scan(
		&alert.ID, &alert.CreatedAt, &alert.EventKey, &alert.Severity, &alert.Title,
		&alert.Detail, &alert.Status, &alert.Attempts, &alert.NextAttempt,
		&alert.SentAt, &alert.LastError,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read due alert: %w", err)
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE alert_outbox
		SET status='sending', attempts=attempts+1, next_attempt=?
		WHERE id=? AND status IN ('pending', 'sending') AND next_attempt<=?`,
		float64(now.Add(lease).Unix()), alert.ID, float64(now.Unix()))
	if err != nil {
		return nil, fmt.Errorf("lease alert %d: %w", alert.ID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("check alert lease %d: %w", alert.ID, err)
	}
	if affected != 1 {
		return nil, errors.New("alert was claimed by another worker")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit alert claim: %w", err)
	}
	alert.Status = "sending"
	alert.Attempts++
	return &alert, nil
}

func (s *Store) MarkAlertSent(ctx context.Context, alertID int64, sentAt time.Time) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE alert_outbox
		SET status='sent', sent_at=?, last_error='', next_attempt=0
		WHERE id=? AND status='sending'`,
		sentAt.UTC().Format(time.RFC3339), alertID)
	if err != nil {
		return fmt.Errorf("mark alert %d sent: %w", alertID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check alert %d sent update: %w", alertID, err)
	}
	if affected == 0 {
		return errors.New("alert is not currently leased")
	}
	return nil
}

func (s *Store) ScheduleAlertRetry(ctx context.Context, alertID int64, retryAt time.Time, lastError string, permanent bool) error {
	lastError = strings.TrimSpace(lastError)
	if len(lastError) > 300 {
		lastError = lastError[:300]
	}
	status := "pending"
	nextAttempt := float64(retryAt.Unix())
	if permanent {
		status = "failed"
		nextAttempt = 0
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE alert_outbox
		SET status=?, next_attempt=?, last_error=?
		WHERE id=? AND status='sending'`, status, nextAttempt, lastError, alertID)
	if err != nil {
		return fmt.Errorf("schedule retry for alert %d: %w", alertID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check alert %d retry update: %w", alertID, err)
	}
	if affected == 0 {
		return errors.New("alert is not currently leased")
	}
	return nil
}

func (s *Store) Alerts(ctx context.Context, limit int) ([]Alert, error) {
	if limit < 1 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, created_at, event_key, severity, title, detail, status,
		       attempts, next_attempt, COALESCE(sent_at, ''), COALESCE(last_error, '')
		FROM alert_outbox ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("read alerts: %w", err)
	}
	defer rows.Close()
	items := make([]Alert, 0)
	for rows.Next() {
		var item Alert
		if err := rows.Scan(
			&item.ID, &item.CreatedAt, &item.EventKey, &item.Severity, &item.Title,
			&item.Detail, &item.Status, &item.Attempts, &item.NextAttempt,
			&item.SentAt, &item.LastError,
		); err != nil {
			return nil, fmt.Errorf("scan alert: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate alerts: %w", err)
	}
	return items, nil
}

func (s *Store) AlertSummary(ctx context.Context) (AlertCounts, error) {
	var counts AlertCounts
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status='sending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status='sent' THEN 1 ELSE 0 END), 0)
		FROM alert_outbox`).Scan(&counts.Pending, &counts.Sending, &counts.Failed, &counts.Sent)
	if err != nil {
		return AlertCounts{}, fmt.Errorf("summarize alert queue: %w", err)
	}
	var latest Alert
	err = s.db.QueryRowContext(ctx, `
		SELECT id, created_at, event_key, severity, title, detail, status,
		       attempts, next_attempt, COALESCE(sent_at, ''), COALESCE(last_error, '')
		FROM alert_outbox ORDER BY id DESC LIMIT 1`).Scan(
		&latest.ID, &latest.CreatedAt, &latest.EventKey, &latest.Severity, &latest.Title,
		&latest.Detail, &latest.Status, &latest.Attempts, &latest.NextAttempt,
		&latest.SentAt, &latest.LastError,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return counts, nil
	}
	if err != nil {
		return AlertCounts{}, fmt.Errorf("read latest alert: %w", err)
	}
	counts.Latest = &latest
	return counts, nil
}
