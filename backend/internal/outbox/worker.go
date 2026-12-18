// Package outbox implements a PostgreSQL-backed transactional outbox for
// at-least-once email delivery. Bookings and cancellations enqueue messages
// inside the same database transaction; a background worker claims due rows
// via FOR UPDATE SKIP LOCKED with a lease, sends outside any DB lock, and
// retries with exponential backoff on SMTP failure or process crash.
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"seats/internal/db"
	"seats/internal/mailer"
)

const (
	KindRegistration = "registration"
	KindPromotion    = "promotion"
	KindCancellation = "cancellation"

	defaultPollInterval  = 1 * time.Second
	defaultLeaseDuration = 30 * time.Second
	defaultBatchSize     = 20
	defaultMaxAttempts   = 5
	defaultBaseBackoff   = 2 * time.Second
	maxBackoff           = 1 * time.Minute
)

// Sender delivers an email over an external transport (e.g. SMTP / Mailpit).
type Sender interface {
	SendRegistration(ctx context.Context, msg mailer.RegistrationEmail) error
	SendPromotion(ctx context.Context, msg mailer.PromotionEmail) error
	SendCancellation(ctx context.Context, msg mailer.CancellationEmail) error
}

// EnqueueRegistration records a signup email inside the caller's transaction.
func EnqueueRegistration(ctx context.Context, q *db.Queries, msg mailer.RegistrationEmail) error {
	return enqueue(ctx, q, KindRegistration, msg.To, msg)
}

// EnqueuePromotion records a waitlist promotion email inside the caller's transaction.
func EnqueuePromotion(ctx context.Context, q *db.Queries, msg mailer.PromotionEmail) error {
	return enqueue(ctx, q, KindPromotion, msg.To, msg)
}

// EnqueueCancellation records a cancellation receipt inside the caller's transaction.
func EnqueueCancellation(ctx context.Context, q *db.Queries, msg mailer.CancellationEmail) error {
	return enqueue(ctx, q, KindCancellation, msg.To, msg)
}

func enqueue(ctx context.Context, q *db.Queries, kind, recipient string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal %s outbox payload: %w", kind, err)
	}
	if _, err := q.EnqueueEmail(ctx, db.EnqueueEmailParams{
		Kind:           kind,
		RecipientEmail: recipient,
		Payload:        raw,
	}); err != nil {
		return fmt.Errorf("enqueue %s email: %w", kind, err)
	}
	return nil
}

// Worker polls email_outbox and delivers pending messages via Sender.
type Worker struct {
	q             *db.Queries
	sender        Sender
	logger        *slog.Logger
	pollInterval  time.Duration
	leaseDuration time.Duration
	batchSize     int32
	maxAttempts   int
	baseBackoff   time.Duration
	now           func() time.Time
	wake          chan struct{}
}

// NewWorker returns a Worker with production defaults. Leaving now nil lets
// PostgreSQL's own clock govern due/lease timestamps, avoiding app-vs-DB skew.
func NewWorker(pool *pgxpool.Pool, sender Sender, logger *slog.Logger) *Worker {
	return &Worker{
		q:             db.New(pool),
		sender:        sender,
		logger:        logger,
		pollInterval:  defaultPollInterval,
		leaseDuration: defaultLeaseDuration,
		batchSize:     defaultBatchSize,
		maxAttempts:   defaultMaxAttempts,
		baseBackoff:   defaultBaseBackoff,
		wake:          make(chan struct{}, 1),
	}
}

func (w *Worker) asOf() *time.Time {
	if w.now == nil {
		return nil
	}
	t := w.now().UTC()
	return &t
}

// Notify wakes the worker immediately after a transaction commits. Non-blocking
// so callers never wait on email delivery.
func (w *Worker) Notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run drains pending outbox messages until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	w.drain(ctx)

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
			w.drain(ctx)
		case <-ticker.C:
			w.drain(ctx)
		}
	}
}

func (w *Worker) drain(ctx context.Context) {
	for ctx.Err() == nil {
		n, err := w.ProcessOnce(ctx)
		if err != nil {
			if ctx.Err() == nil && w.logger != nil {
				w.logger.Warn("outbox poll failed", "err", err)
			}
			return
		}
		if n < int(w.batchSize) {
			return
		}
	}
}

// ProcessOnce claims one batch of due outbox messages and attempts delivery.
// Returning the number of claimed rows lets callers drain full batches and
// lets tests drive the worker deterministically without sleeps.
func (w *Worker) ProcessOnce(ctx context.Context) (int, error) {
	rows, err := w.q.ClaimOutboxBatch(ctx, db.ClaimOutboxBatchParams{
		AsOf:       w.asOf(),
		LeaseSecs:  w.leaseDuration.Seconds(),
		BatchLimit: w.batchSize,
	})
	if err != nil {
		return 0, fmt.Errorf("claim outbox batch: %w", err)
	}

	for _, row := range rows {
		sendErr := w.dispatch(ctx, row)
		// Complete status bookkeeping even if ctx is shutting down, so a
		// delivered email is not left pending for duplicate redelivery.
		bookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		if sendErr == nil {
			if err := w.q.MarkOutboxSent(bookCtx, row.ID); err != nil && w.logger != nil {
				w.logger.Warn("failed to mark outbox sent", "id", row.ID, "err", err)
			}
			cancel()
			continue
		}

		errText := pgtype.Text{String: sendErr.Error(), Valid: true}
		if int(row.Attempts) >= w.maxAttempts {
			if err := w.q.MarkOutboxFailed(bookCtx, db.MarkOutboxFailedParams{
				ID:        row.ID,
				LastError: errText,
			}); err != nil && w.logger != nil {
				w.logger.Warn("failed to mark outbox failed", "id", row.ID, "err", err)
			}
			if w.logger != nil {
				w.logger.Error("outbox email dead-lettered", "id", row.ID, "kind", row.Kind, "attempts", row.Attempts, "err", sendErr)
			}
			cancel()
			continue
		}

		delay := w.backoffFor(int(row.Attempts))
		if err := w.q.RescheduleOutbox(bookCtx, db.RescheduleOutboxParams{
			ID:        row.ID,
			AsOf:      w.asOf(),
			DelaySecs: delay.Seconds(),
			LastError: errText,
		}); err != nil && w.logger != nil {
			w.logger.Warn("failed to reschedule outbox row", "id", row.ID, "err", err)
		}
		if w.logger != nil {
			w.logger.Warn("outbox delivery failed, scheduled retry", "id", row.ID, "kind", row.Kind, "attempt", row.Attempts, "retry_in", delay, "err", sendErr)
		}
		cancel()
	}
	return len(rows), nil
}

func (w *Worker) dispatch(ctx context.Context, row db.EmailOutbox) error {
	switch row.Kind {
	case KindRegistration:
		var msg mailer.RegistrationEmail
		if err := json.Unmarshal(row.Payload, &msg); err != nil {
			return fmt.Errorf("unmarshal registration payload: %w", err)
		}
		return w.sender.SendRegistration(ctx, msg)
	case KindPromotion:
		var msg mailer.PromotionEmail
		if err := json.Unmarshal(row.Payload, &msg); err != nil {
			return fmt.Errorf("unmarshal promotion payload: %w", err)
		}
		return w.sender.SendPromotion(ctx, msg)
	case KindCancellation:
		var msg mailer.CancellationEmail
		if err := json.Unmarshal(row.Payload, &msg); err != nil {
			return fmt.Errorf("unmarshal cancellation payload: %w", err)
		}
		return w.sender.SendCancellation(ctx, msg)
	default:
		return fmt.Errorf("unknown outbox kind %q", row.Kind)
	}
}

func (w *Worker) backoffFor(attempt int) time.Duration {
	if attempt < 1 {
		return w.baseBackoff
	}
	delay := w.baseBackoff << (attempt - 1)
	if delay > maxBackoff || delay <= 0 {
		return maxBackoff
	}
	return delay
}
