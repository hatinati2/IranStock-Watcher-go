package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Delivery struct {
	ID          int64
	Destination string
	Attempts    int
	Message     Message
}

// ClaimDueDeliveries leases pending or expired in-flight deliveries. The lease
// makes a crashed worker's items eligible again without keeping them stuck.
func (s *Store) ClaimDueDeliveries(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]Delivery, error) {
	if lease < 5*time.Second {
		lease = 45 * time.Second
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	nowUnix := float64(now.Unix())
	leaseUntil := float64(now.Add(lease).Unix())

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin delivery claim: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT d.id, d.destination, d.attempts,
		       m.id, m.source, m.external_id, m.symbol, m.title,
		       COALESCE(m.body, ''), COALESCE(m.published_at, ''),
		       COALESCE(m.url, ''), m.created_at
		FROM deliveries d
		JOIN messages m ON m.id = d.message_id
		WHERE d.status IN ('pending', 'sending') AND d.next_attempt <= ?
		ORDER BY d.id
		LIMIT ?`, nowUnix, limit)
	if err != nil {
		return nil, fmt.Errorf("query due deliveries: %w", err)
	}
	var candidates []Delivery
	for rows.Next() {
		var item Delivery
		if err := rows.Scan(
			&item.ID, &item.Destination, &item.Attempts,
			&item.Message.ID, &item.Message.Source, &item.Message.ExternalID,
			&item.Message.Symbol, &item.Message.Title, &item.Message.Body,
			&item.Message.PublishedAt, &item.Message.URL, &item.Message.CreatedAt,
		); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan due delivery: %w", err)
		}
		candidates = append(candidates, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate due deliveries: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close due deliveries: %w", err)
	}

	claimed := make([]Delivery, 0, len(candidates))
	for _, item := range candidates {
		result, err := tx.ExecContext(ctx, `
			UPDATE deliveries
			SET status = 'sending', attempts = attempts + 1, next_attempt = ?
			WHERE id = ? AND status IN ('pending', 'sending') AND next_attempt <= ?`,
			leaseUntil, item.ID, nowUnix)
		if err != nil {
			return nil, fmt.Errorf("lease delivery %d: %w", item.ID, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("check delivery lease %d: %w", item.ID, err)
		}
		if affected == 1 {
			item.Attempts++
			claimed = append(claimed, item)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit delivery claim: %w", err)
	}
	return claimed, nil
}

func (s *Store) MarkDeliverySent(ctx context.Context, deliveryID int64, sentAt time.Time) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE deliveries
		SET status = 'sent', sent_at = ?, last_error = '', next_attempt = 0
		WHERE id = ? AND status = 'sending'`, sentAt.UTC().Format(time.RFC3339), deliveryID)
	if err != nil {
		return fmt.Errorf("mark delivery %d sent: %w", deliveryID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check delivery %d sent update: %w", deliveryID, err)
	}
	if affected == 0 {
		return errors.New("delivery is not currently leased")
	}
	return nil
}

// ScheduleDeliveryRetry moves a leased delivery back to pending or marks it
// terminally failed. Error text is bounded and never includes request URLs.
func (s *Store) ScheduleDeliveryRetry(ctx context.Context, deliveryID int64, retryAt time.Time, lastError string, permanent bool) error {
	lastError = strings.TrimSpace(lastError)
	if len(lastError) > 500 {
		lastError = lastError[:500]
	}
	status := "pending"
	nextAttempt := float64(retryAt.Unix())
	if permanent {
		status = "failed"
		nextAttempt = 0
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE deliveries
		SET status = ?, next_attempt = ?, last_error = ?
		WHERE id = ? AND status = 'sending'`, status, nextAttempt, lastError, deliveryID)
	if err != nil {
		return fmt.Errorf("schedule retry for delivery %d: %w", deliveryID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check delivery %d retry update: %w", deliveryID, err)
	}
	if affected == 0 {
		return errors.New("delivery is not currently leased")
	}
	return nil
}

func (s *Store) DeliveryCounts(ctx context.Context) (pending, sending, failed int, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'sending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)
		FROM deliveries`).Scan(&pending, &sending, &failed)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("count delivery states: %w", err)
	}
	return pending, sending, failed, nil
}

var _ = sql.ErrNoRows
