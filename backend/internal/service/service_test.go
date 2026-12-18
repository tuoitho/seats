package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"seats/internal/mailer"
	"seats/internal/outbox"
	"seats/internal/testdb"
)

// These tests run against real PostgreSQL because the failure modes that
// matter (overbooking, double promotion, queue jumping) live in transactions
// and locks, which mocks cannot reproduce.

func newTestService(t *testing.T) *Service {
	t.Helper()
	return New(testdb.New(t, "test_service"))
}

func createEvent(t *testing.T, s *Service, capacity int) uuid.UUID {
	t.Helper()
	e, err := s.CreateEvent(context.Background(), CreateEventInput{
		Title: "Test event", StartsAt: time.Now().Add(24 * time.Hour), Capacity: capacity,
	})
	if err != nil {
		t.Fatalf("create event: %v", err)
	}
	return e.ID
}

func register(t *testing.T, s *Service, eventID uuid.UUID, name string) RegistrationResult {
	t.Helper()
	r, err := s.Register(context.Background(), eventID, name, name+"@example.com")
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	return r
}

func detail(t *testing.T, s *Service, eventID uuid.UUID) EventDetail {
	t.Helper()
	d, err := s.GetEventDetail(context.Background(), eventID)
	if err != nil {
		t.Fatalf("get detail: %v", err)
	}
	return d
}

func attendeeNames(d EventDetail) []string {
	names := []string{}
	for _, a := range d.Attendees {
		names = append(names, a.Name)
	}
	return names
}

// waitlistNames also asserts that positions are contiguous from 1.
func waitlistNames(t *testing.T, d EventDetail) []string {
	t.Helper()
	names := []string{}
	for i, w := range d.Waitlist {
		if w.Position != i+1 {
			t.Fatalf("waitlist position %d at index %d", w.Position, i)
		}
		names = append(names, w.Name)
	}
	return names
}

func assertNames(t *testing.T, label string, got []string, want ...string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestRegister_FillsCapacityThenWaitlistsInOrder(t *testing.T) {
	s := newTestService(t)
	ev := createEvent(t, s, 3)

	for i, name := range []string{"a", "b", "c", "d", "e", "f"} {
		r := register(t, s, ev, name)
		if i < 3 {
			if r.Status != StatusConfirmed || r.WaitlistPosition != nil {
				t.Fatalf("%s: got %s pos=%v, want confirmed", name, r.Status, r.WaitlistPosition)
			}
			continue
		}
		if r.Status != StatusWaitlisted || r.WaitlistPosition == nil || *r.WaitlistPosition != i-2 {
			t.Fatalf("%s: got %s pos=%v, want waitlisted #%d", name, r.Status, r.WaitlistPosition, i-2)
		}
	}

	d := detail(t, s, ev)
	if d.SeatsLeft != 0 || d.ConfirmedCount != 3 || d.WaitlistCount != 3 {
		t.Fatalf("counts: seats_left=%d confirmed=%d waitlist=%d", d.SeatsLeft, d.ConfirmedCount, d.WaitlistCount)
	}
	assertNames(t, "attendees", attendeeNames(d), "a", "b", "c")
	assertNames(t, "waitlist", waitlistNames(t, d), "d", "e", "f")
}

func TestCancelConfirmed_PromotesFirstWaitlisted(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	ev := createEvent(t, s, 2)
	a := register(t, s, ev, "a")
	register(t, s, ev, "b")
	register(t, s, ev, "c")
	d := register(t, s, ev, "d")

	res, err := s.Cancel(ctx, a.CancelToken)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if !res.Promoted || res.PreviousStatus != StatusConfirmed {
		t.Fatalf("cancel result = %+v, want promoted from confirmed", res)
	}

	got := detail(t, s, ev)
	assertNames(t, "attendees", attendeeNames(got), "b", "c")
	assertNames(t, "waitlist", waitlistNames(t, got), "d")

	p, err := s.PreviewCancellation(ctx, d.CancelToken)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if p.WaitlistPosition == nil || *p.WaitlistPosition != 1 {
		t.Fatalf("d position = %v, want 1", p.WaitlistPosition)
	}
}

func TestCancelWaitlisted_DoesNotPromote(t *testing.T) {
	s := newTestService(t)
	ev := createEvent(t, s, 1)
	register(t, s, ev, "a")
	register(t, s, ev, "b")
	c := register(t, s, ev, "c")
	register(t, s, ev, "d")

	res, err := s.Cancel(context.Background(), c.CancelToken)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if res.Promoted || res.PreviousStatus != StatusWaitlisted {
		t.Fatalf("cancel result = %+v, want no promotion", res)
	}

	got := detail(t, s, ev)
	assertNames(t, "attendees", attendeeNames(got), "a")
	assertNames(t, "waitlist", waitlistNames(t, got), "b", "d")
}

func TestCancelConfirmed_WithEmptyWaitlistFreesSeat(t *testing.T) {
	s := newTestService(t)
	ev := createEvent(t, s, 2)
	a := register(t, s, ev, "a")
	register(t, s, ev, "b")

	res, err := s.Cancel(context.Background(), a.CancelToken)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if res.Promoted {
		t.Fatal("promoted with an empty waitlist")
	}
	if got := detail(t, s, ev); got.SeatsLeft != 1 {
		t.Fatalf("seats_left = %d, want 1", got.SeatsLeft)
	}
}

func TestCancelTwice_Sequential_PromotesOnlyOnce(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	ev := createEvent(t, s, 1)
	a := register(t, s, ev, "a")
	register(t, s, ev, "b")
	register(t, s, ev, "c")

	if _, err := s.Cancel(ctx, a.CancelToken); err != nil {
		t.Fatalf("first cancel: %v", err)
	}
	if _, err := s.Cancel(ctx, a.CancelToken); !errors.Is(err, ErrAlreadyCancelled) {
		t.Fatalf("second cancel err = %v, want ErrAlreadyCancelled", err)
	}

	got := detail(t, s, ev)
	assertNames(t, "attendees", attendeeNames(got), "b")
	assertNames(t, "waitlist", waitlistNames(t, got), "c")
}

func TestCancelTwice_Concurrent_PromotesOnlyOnce(t *testing.T) {
	s := newTestService(t)
	ev := createEvent(t, s, 1)
	a := register(t, s, ev, "a")
	register(t, s, ev, "b")
	register(t, s, ev, "c")

	const n = 10
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Cancel(context.Background(), a.CancelToken)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	ok, already := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrAlreadyCancelled):
			already++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || already != n-1 {
		t.Fatalf("ok=%d already=%d, want 1 and %d", ok, already, n-1)
	}

	got := detail(t, s, ev)
	assertNames(t, "attendees", attendeeNames(got), "b")
	assertNames(t, "waitlist", waitlistNames(t, got), "c")
}

func TestRegister_DuplicateEmailRejectedThenAllowedAfterCancel(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	ev := createEvent(t, s, 1)
	register(t, s, ev, "x")

	alice, err := s.Register(ctx, ev, "Alice", "  Alice@Example.COM ")
	if err != nil {
		t.Fatalf("register alice: %v", err)
	}
	if alice.Email != "alice@example.com" {
		t.Fatalf("email not normalized: %q", alice.Email)
	}
	register(t, s, ev, "bob")

	if _, err := s.Register(ctx, ev, "Alice again", "alice@example.com"); !errors.Is(err, ErrAlreadyRegistered) {
		t.Fatalf("duplicate err = %v, want ErrAlreadyRegistered", err)
	}

	if _, err := s.Cancel(ctx, alice.CancelToken); err != nil {
		t.Fatalf("cancel alice: %v", err)
	}
	again, err := s.Register(ctx, ev, "Alice", "alice@example.com")
	if err != nil {
		t.Fatalf("re-register: %v", err)
	}
	if again.WaitlistPosition == nil || *again.WaitlistPosition != 2 {
		t.Fatalf("re-signup position = %v, want 2 (back of the queue)", again.WaitlistPosition)
	}
}

func TestRegister_ConcurrentSignupsNeverOverbook(t *testing.T) {
	s := newTestService(t)
	ev := createEvent(t, s, 5)

	const n = 20
	results := make(chan RegistrationResult, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := s.Register(context.Background(), ev, fmt.Sprintf("user%d", i), fmt.Sprintf("user%d@example.com", i))
			if err != nil {
				t.Errorf("register: %v", err)
				return
			}
			results <- r
		}()
	}
	wg.Wait()
	close(results)

	confirmed := 0
	var positions []int
	for r := range results {
		switch r.Status {
		case StatusConfirmed:
			confirmed++
		case StatusWaitlisted:
			positions = append(positions, *r.WaitlistPosition)
		}
	}
	sort.Ints(positions)
	if confirmed != 5 || len(positions) != 15 {
		t.Fatalf("confirmed=%d waitlisted=%d, want 5 and 15", confirmed, len(positions))
	}
	for i, p := range positions {
		if p != i+1 {
			t.Fatalf("reported positions %v are not 1..15", positions)
		}
	}
	if d := detail(t, s, ev); d.ConfirmedCount != 5 || d.WaitlistCount != 15 {
		t.Fatalf("stored confirmed=%d waitlist=%d", d.ConfirmedCount, d.WaitlistCount)
	}
}

func TestCancelAndSignupRace_WaitlistKeepsPriority(t *testing.T) {
	s := newTestService(t)
	for i := range 15 {
		ev := createEvent(t, s, 2)
		a := register(t, s, ev, "a")
		register(t, s, ev, "b")
		register(t, s, ev, "waiting")

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := s.Cancel(context.Background(), a.CancelToken); err != nil {
				t.Errorf("cancel: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := s.Register(context.Background(), ev, "newcomer", "newcomer@example.com"); err != nil {
				t.Errorf("register: %v", err)
			}
		}()
		wg.Wait()

		d := detail(t, s, ev)
		assertNames(t, fmt.Sprintf("round %d attendees", i), attendeeNames(d), "b", "waiting")
		assertNames(t, fmt.Sprintf("round %d waitlist", i), waitlistNames(t, d), "newcomer")
	}
}

func TestRegister_ClosedOnceEventStarted(t *testing.T) {
	s := newTestService(t)
	ev := createEvent(t, s, 5)
	s.now = func() time.Time { return time.Now().Add(48 * time.Hour) }

	if _, err := s.Register(context.Background(), ev, "late", "late@example.com"); !errors.Is(err, ErrEventStarted) {
		t.Fatalf("err = %v, want ErrEventStarted", err)
	}
}

func TestUnknownEventAndToken_ReturnNotFound(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()

	if _, err := s.Register(ctx, uuid.New(), "a", "a@example.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("register unknown event err = %v", err)
	}
	if _, err := s.GetEventDetail(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("detail unknown event err = %v", err)
	}
	if _, err := s.Cancel(ctx, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel unknown token err = %v", err)
	}
	if _, err := s.PreviewCancellation(ctx, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("preview unknown token err = %v", err)
	}
}

type fakeSender struct {
	registrations []mailer.RegistrationEmail
	promotions    []mailer.PromotionEmail
	cancellations []mailer.CancellationEmail
}

func (f *fakeSender) SendRegistration(_ context.Context, m mailer.RegistrationEmail) error {
	f.registrations = append(f.registrations, m)
	return nil
}

func (f *fakeSender) SendPromotion(_ context.Context, m mailer.PromotionEmail) error {
	f.promotions = append(f.promotions, m)
	return nil
}

func (f *fakeSender) SendCancellation(_ context.Context, m mailer.CancellationEmail) error {
	f.cancellations = append(f.cancellations, m)
	return nil
}

func TestOutbox_EnqueuesAtomicallyAndDeliversSignupCancelPromotion(t *testing.T) {
	pool := testdb.New(t, "test_service")
	notified := 0
	s := New(pool, WithPublicURL("http://localhost:8080"), WithOutboxNotify(func() { notified++ }))
	ev := createEvent(t, s, 1)

	a := register(t, s, ev, "ada")
	register(t, s, ev, "alan")

	// Duplicate email rolls back its transaction and must not enqueue an outbox row.
	if _, err := s.Register(context.Background(), ev, "ada dup", "ADA@example.com"); !errors.Is(err, ErrAlreadyRegistered) {
		t.Fatalf("duplicate err = %v, want ErrAlreadyRegistered", err)
	}

	if _, err := s.Cancel(context.Background(), a.CancelToken); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if notified != 3 {
		t.Fatalf("outbox notifier called %d times, want 3 (2 signups + 1 cancel)", notified)
	}

	sender := &fakeSender{}
	worker := outbox.NewWorker(pool, sender, nil)
	processed, err := worker.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("process outbox: %v", err)
	}
	if processed != 4 {
		t.Fatalf("processed %d outbox rows, want 4 (2 registrations + 1 cancel + 1 promotion)", processed)
	}

	if len(sender.registrations) != 2 {
		t.Fatalf("sent %d registration emails, want 2", len(sender.registrations))
	}
	if sender.registrations[0].To != "ada@example.com" || sender.registrations[0].CancelURL != "http://localhost:8080/cancel/"+a.CancelToken {
		t.Fatalf("unexpected first registration email: %+v", sender.registrations[0])
	}
	if sender.registrations[1].To != "alan@example.com" || sender.registrations[1].WaitlistPosition == nil || *sender.registrations[1].WaitlistPosition != 1 {
		t.Fatalf("unexpected waitlist registration email: %+v", sender.registrations[1])
	}
	if len(sender.cancellations) != 1 || sender.cancellations[0].To != "ada@example.com" {
		t.Fatalf("unexpected cancellation emails: %+v", sender.cancellations)
	}
	if len(sender.promotions) != 1 || sender.promotions[0].To != "alan@example.com" {
		t.Fatalf("unexpected promotion emails: %+v", sender.promotions)
	}

	// Delivered rows must have their payload scrubbed so raw cancel tokens do not linger in DB.
	var unScrubbed int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM email_outbox WHERE status != 'sent' OR payload != '{}'::jsonb`).Scan(&unScrubbed); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if unScrubbed != 0 {
		t.Fatalf("found %d outbox rows not marked sent or still retaining payload", unScrubbed)
	}
}
