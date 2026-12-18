package outbox

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"seats/internal/db"
	"seats/internal/mailer"
	"seats/internal/testdb"
)

type stubSender struct {
	mu       sync.Mutex
	failLeft int
	sentTo   []string
}

func (s *stubSender) record(to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failLeft > 0 {
		s.failLeft--
		return errors.New("smtp connection refused")
	}
	s.sentTo = append(s.sentTo, to)
	return nil
}

func (s *stubSender) SendRegistration(_ context.Context, m mailer.RegistrationEmail) error {
	return s.record(m.To)
}
func (s *stubSender) SendPromotion(_ context.Context, m mailer.PromotionEmail) error {
	return s.record(m.To)
}
func (s *stubSender) SendCancellation(_ context.Context, m mailer.CancellationEmail) error {
	return s.record(m.To)
}

func TestWorker_RetriesAfterSMTPOutageAndScrubsPayload(t *testing.T) {
	pool := testdb.New(t, "test_outbox")
	ctx := context.Background()
	q := db.New(pool)

	if err := EnqueuePromotion(ctx, q, mailer.PromotionEmail{
		To:         "promoted@example.com",
		Name:       "Edsger",
		EventTitle: "Roundtable",
		StartsAt:   time.Now().Add(24 * time.Hour),
		EventURL:   "http://localhost:8080/events/1",
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	clock := time.Now().UTC().Add(time.Second)
	sender := &stubSender{failLeft: 2}
	w := NewWorker(pool, sender, nil)
	w.now = func() time.Time { return clock }
	w.baseBackoff = 5 * time.Second

	// Attempt 1 fails -> stays pending, scheduled for +5s.
	if n, err := w.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt 1: n=%d err=%v", n, err)
	}
	if len(sender.sentTo) != 0 {
		t.Fatalf("unexpected delivery on failed attempt: %v", sender.sentTo)
	}

	// Polling before backoff expires must not re-claim the row.
	clock = clock.Add(2 * time.Second)
	if n, err := w.ProcessOnce(ctx); err != nil || n != 0 {
		t.Fatalf("early poll claimed %d rows, err=%v", n, err)
	}

	// Attempt 2 fails -> stays pending, scheduled for +10s.
	clock = clock.Add(4 * time.Second)
	if n, err := w.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt 2: n=%d err=%v", n, err)
	}

	// SMTP recovers -> attempt 3 succeeds and scrubs payload.
	clock = clock.Add(11 * time.Second)
	if n, err := w.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("attempt 3: n=%d err=%v", n, err)
	}
	if len(sender.sentTo) != 1 || sender.sentTo[0] != "promoted@example.com" {
		t.Fatalf("sentTo = %v, want [promoted@example.com]", sender.sentTo)
	}

	var status, payload string
	var attempts int
	if err := pool.QueryRow(ctx, `SELECT status, attempts, payload::text FROM email_outbox`).Scan(&status, &attempts, &payload); err != nil {
		t.Fatalf("inspect row: %v", err)
	}
	if status != "sent" || attempts != 3 || payload != "{}" {
		t.Fatalf("row = status:%s attempts:%d payload:%s", status, attempts, payload)
	}
}

func TestWorker_DeadLettersAfterMaxAttempts(t *testing.T) {
	pool := testdb.New(t, "test_outbox")
	ctx := context.Background()
	q := db.New(pool)

	if err := EnqueueRegistration(ctx, q, mailer.RegistrationEmail{
		To:        "user@example.com",
		Name:      "User",
		CancelURL: "http://localhost:8080/cancel/secret-raw-token",
		Status:    "confirmed",
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	clock := time.Now().UTC().Add(time.Second)
	sender := &stubSender{failLeft: 10}
	w := NewWorker(pool, sender, nil)
	w.maxAttempts = 3
	w.baseBackoff = time.Second
	w.now = func() time.Time { return clock }

	for range 3 {
		if n, err := w.ProcessOnce(ctx); err != nil || n != 1 {
			t.Fatalf("expected claim 1, got n=%d err=%v", n, err)
		}
		clock = clock.Add(time.Minute)
	}

	var status, payload, lastErr string
	if err := pool.QueryRow(ctx, `SELECT status, payload::text, COALESCE(last_error, '') FROM email_outbox`).Scan(&status, &payload, &lastErr); err != nil {
		t.Fatalf("inspect row: %v", err)
	}
	if status != "failed" || payload != "{}" || lastErr == "" {
		t.Fatalf("row = status:%s payload:%s last_error:%q", status, payload, lastErr)
	}
	// Must not be claimed again once dead-lettered.
	if n, err := w.ProcessOnce(ctx); err != nil || n != 0 {
		t.Fatalf("dead-lettered row claimed again: n=%d err=%v", n, err)
	}
}

func TestWorker_RecoversExpiredLeaseAfterCrash(t *testing.T) {
	pool := testdb.New(t, "test_outbox")
	ctx := context.Background()
	q := db.New(pool)

	if err := EnqueuePromotion(ctx, q, mailer.PromotionEmail{To: "crash@example.com", Name: "Crash"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// Simulate worker 1 claiming the batch and crashing before marking sent.
	t0 := time.Now().UTC().Add(time.Second)
	claimed, err := q.ClaimOutboxBatch(ctx, db.ClaimOutboxBatchParams{
		AsOf:       &t0,
		LeaseSecs:  30,
		BatchLimit: 10,
	})
	if err != nil || len(claimed) != 1 {
		t.Fatalf("simulate crash claim: len=%d err=%v", len(claimed), err)
	}

	// Worker 2 running before lease expires sees nothing.
	sender := &stubSender{}
	w2 := NewWorker(pool, sender, nil)
	w2.now = func() time.Time { return t0.Add(10 * time.Second) }
	if n, err := w2.ProcessOnce(ctx); err != nil || n != 0 {
		t.Fatalf("before lease expiry: n=%d err=%v", n, err)
	}

	// After the 30s lease expires, worker 2 reclaims and delivers it.
	w2.now = func() time.Time { return t0.Add(31 * time.Second) }
	if n, err := w2.ProcessOnce(ctx); err != nil || n != 1 {
		t.Fatalf("after lease expiry: n=%d err=%v", n, err)
	}
	if len(sender.sentTo) != 1 || sender.sentTo[0] != "crash@example.com" {
		t.Fatalf("sentTo = %v, want [crash@example.com]", sender.sentTo)
	}
}

func TestWorker_ConcurrentWorkersSkipLockedDeliverOnce(t *testing.T) {
	pool := testdb.New(t, "test_outbox")
	ctx := context.Background()
	q := db.New(pool)

	const total = 20
	for i := range total {
		if err := EnqueuePromotion(ctx, q, mailer.PromotionEmail{
			To:   fmt.Sprintf("user%d@example.com", i),
			Name: fmt.Sprintf("User %d", i),
		}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}

	sender := &stubSender{}
	const workers = 8
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := NewWorker(pool, sender, nil)
			w.batchSize = 5
			for {
				n, err := w.ProcessOnce(ctx)
				if err != nil {
					t.Errorf("process: %v", err)
					return
				}
				if n == 0 {
					return
				}
			}
		}()
	}
	wg.Wait()

	if len(sender.sentTo) != total {
		t.Fatalf("delivered %d emails, want %d (must be no duplicates or drops)", len(sender.sentTo), total)
	}
	seen := map[string]bool{}
	for _, to := range sender.sentTo {
		if seen[to] {
			t.Fatalf("duplicate delivery to %s", to)
		}
		seen[to] = true
	}
}
