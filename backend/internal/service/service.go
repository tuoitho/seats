// Package service holds the booking and waitlist rules. Every operation that
// can change who holds a seat runs in one transaction that first locks the
// event row, so capacity checks and promotions never race.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"seats/internal/db"
	"seats/internal/mailer"
)

const (
	StatusConfirmed  = "confirmed"
	StatusWaitlisted = "waitlisted"
	StatusCancelled  = "cancelled"
)

// Mailer dispatches post-commit attendee notifications.
type Mailer interface {
	SendRegistration(ctx context.Context, msg mailer.RegistrationEmail) error
	SendPromotion(ctx context.Context, msg mailer.PromotionEmail) error
	SendCancellation(ctx context.Context, msg mailer.CancellationEmail) error
}

// Option configures optional Service dependencies.
type Option func(*Service)

// WithMailer enables transactional email notifications after bookings commit.
func WithMailer(m Mailer, publicURL string, logger *slog.Logger) Option {
	return func(s *Service) {
		s.mailer = m
		s.publicURL = strings.TrimRight(publicURL, "/")
		s.logger = logger
	}
}

type Service struct {
	pool      *pgxpool.Pool
	q         *db.Queries
	now       func() time.Time
	mailer    Mailer
	publicURL string
	logger    *slog.Logger
}

func New(pool *pgxpool.Pool, opts ...Option) *Service {
	s := &Service{pool: pool, q: db.New(pool), now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

type EventSummary struct {
	ID             uuid.UUID `json:"id"`
	Title          string    `json:"title"`
	StartsAt       time.Time `json:"starts_at"`
	Capacity       int       `json:"capacity"`
	ConfirmedCount int       `json:"confirmed_count"`
	WaitlistCount  int       `json:"waitlist_count"`
	SeatsLeft      int       `json:"seats_left"`
	CreatedAt      time.Time `json:"created_at"`
}

type Attendee struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	JoinedAt time.Time `json:"joined_at"`
}

type WaitlistEntry struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Position int       `json:"position"`
	JoinedAt time.Time `json:"joined_at"`
}

// EventDetail is the public event page. It intentionally carries names only:
// no emails and no tokens.
type EventDetail struct {
	EventSummary
	Attendees []Attendee      `json:"attendees"`
	Waitlist  []WaitlistEntry `json:"waitlist"`
}

type RegistrationResult struct {
	ID               int64     `json:"id"`
	EventID          uuid.UUID `json:"event_id"`
	Name             string    `json:"name"`
	Email            string    `json:"email"`
	Status           string    `json:"status"`
	WaitlistPosition *int      `json:"waitlist_position"`
	CancelToken      string    `json:"cancel_token"`
}

type CancellationPreview struct {
	EventID          uuid.UUID `json:"event_id"`
	EventTitle       string    `json:"event_title"`
	StartsAt         time.Time `json:"starts_at"`
	Name             string    `json:"name"`
	Status           string    `json:"status"`
	WaitlistPosition *int      `json:"waitlist_position"`
}

type CancelResult struct {
	EventID        uuid.UUID `json:"event_id"`
	PreviousStatus string    `json:"previous_status"`
	Status         string    `json:"status"`
	// Promoted reports whether a waitlisted attendee took the freed seat. Who
	// was promoted is not disclosed to the canceller.
	Promoted bool `json:"promoted"`
}

type CreateEventInput struct {
	Title    string
	StartsAt time.Time
	Capacity int
}

func (s *Service) CreateEvent(ctx context.Context, in CreateEventInput) (EventSummary, error) {
	var v validator
	title := validateText(&v, "title", in.Title, maxTitleLen)
	validateStartsAt(&v, in.StartsAt, s.now())
	validateCapacity(&v, in.Capacity)
	if err := v.err(); err != nil {
		return EventSummary{}, err
	}

	e, err := s.q.CreateEvent(ctx, db.CreateEventParams{
		Title:    title,
		StartsAt: in.StartsAt.UTC(),
		Capacity: int32(in.Capacity),
	})
	if err != nil {
		return EventSummary{}, fmt.Errorf("create event: %w", err)
	}
	return summarize(e, 0, 0), nil
}

func (s *Service) ListEvents(ctx context.Context) ([]EventSummary, error) {
	rows, err := s.q.ListEventsWithCounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	out := make([]EventSummary, 0, len(rows))
	for _, r := range rows {
		e := db.Event{ID: r.ID, Title: r.Title, StartsAt: r.StartsAt, Capacity: r.Capacity, CreatedAt: r.CreatedAt}
		out = append(out, summarize(e, int(r.ConfirmedCount), int(r.WaitlistCount)))
	}
	return out, nil
}

func (s *Service) GetEventDetail(ctx context.Context, id uuid.UUID) (EventDetail, error) {
	var detail EventDetail
	// Repeatable read gives the event row and its registrations one snapshot.
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		e, err := q.GetEvent(ctx, id)
		if err != nil {
			return mapNoRows(err)
		}
		regs, err := q.ListActiveRegistrations(ctx, id)
		if err != nil {
			return err
		}
		detail.Attendees = []Attendee{}
		detail.Waitlist = []WaitlistEntry{}
		for _, r := range regs {
			switch r.Status {
			case StatusConfirmed:
				detail.Attendees = append(detail.Attendees, Attendee{ID: r.ID, Name: r.Name, JoinedAt: r.CreatedAt})
			case StatusWaitlisted:
				detail.Waitlist = append(detail.Waitlist, WaitlistEntry{
					ID: r.ID, Name: r.Name, Position: len(detail.Waitlist) + 1, JoinedAt: r.CreatedAt,
				})
			}
		}
		detail.EventSummary = summarize(e, len(detail.Attendees), len(detail.Waitlist))
		return nil
	})
	if err != nil {
		return EventDetail{}, err
	}
	return detail, nil
}

// Register confirms the attendee if a seat is free, otherwise appends them to
// the waitlist.
func (s *Service) Register(ctx context.Context, eventID uuid.UUID, name, email string) (RegistrationResult, error) {
	var v validator
	name = validateText(&v, "name", name, maxNameLen)
	email = normalizeEmail(&v, email)
	if err := v.err(); err != nil {
		return RegistrationResult{}, err
	}

	rawToken, tokenHash, err := newCancelToken()
	if err != nil {
		return RegistrationResult{}, fmt.Errorf("generate cancel token: %w", err)
	}

	var (
		res   RegistrationResult
		event db.Event
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)

		var err error
		event, err = q.LockEvent(ctx, eventID)
		if err != nil {
			return mapNoRows(err)
		}
		if !event.StartsAt.After(s.now()) {
			return ErrEventStarted
		}

		confirmed, err := q.CountConfirmed(ctx, eventID)
		if err != nil {
			return err
		}
		status := StatusWaitlisted
		if confirmed < event.Capacity {
			status = StatusConfirmed
		}

		reg, err := q.CreateRegistration(ctx, db.CreateRegistrationParams{
			EventID:         eventID,
			Name:            name,
			Email:           email,
			Status:          status,
			CancelTokenHash: tokenHash,
		})
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_registrations_active_email" {
				return ErrAlreadyRegistered
			}
			return err
		}

		res = RegistrationResult{
			ID: reg.ID, EventID: eventID, Name: reg.Name, Email: reg.Email,
			Status: reg.Status, CancelToken: rawToken,
		}
		if status == StatusWaitlisted {
			pos, err := q.WaitlistPosition(ctx, db.WaitlistPositionParams{EventID: eventID, ID: reg.ID})
			if err != nil {
				return err
			}
			res.WaitlistPosition = intPtr(int(pos))
		}
		return nil
	})
	if err != nil {
		return RegistrationResult{}, err
	}
	if s.mailer != nil {
		if err := s.mailer.SendRegistration(ctx, mailer.RegistrationEmail{
			To:               res.Email,
			Name:             res.Name,
			EventTitle:       event.Title,
			StartsAt:         event.StartsAt,
			EventURL:         fmt.Sprintf("%s/events/%s", s.publicURL, event.ID),
			CancelURL:        fmt.Sprintf("%s/cancel/%s", s.publicURL, rawToken),
			Status:           res.Status,
			WaitlistPosition: res.WaitlistPosition,
		}); err != nil && s.logger != nil {
			s.logger.Warn("failed to send registration email", "event_id", event.ID, "err", err)
		}
	}
	return res, nil
}

// PreviewCancellation is a read-only lookup used by the cancel confirmation
// page. It never changes state.
func (s *Service) PreviewCancellation(ctx context.Context, rawToken string) (CancellationPreview, error) {
	reg, err := s.q.GetRegistrationByTokenHash(ctx, HashToken(rawToken))
	if err != nil {
		return CancellationPreview{}, mapNoRows(err)
	}
	event, err := s.q.GetEvent(ctx, reg.EventID)
	if err != nil {
		return CancellationPreview{}, mapNoRows(err)
	}
	p := CancellationPreview{
		EventID: event.ID, EventTitle: event.Title, StartsAt: event.StartsAt,
		Name: reg.Name, Status: reg.Status,
	}
	if reg.Status == StatusWaitlisted {
		pos, err := s.q.WaitlistPosition(ctx, db.WaitlistPositionParams{EventID: reg.EventID, ID: reg.ID})
		if err != nil {
			return CancellationPreview{}, err
		}
		p.WaitlistPosition = intPtr(int(pos))
	}
	return p, nil
}

// Cancel releases the registration identified by the token. If it held a
// confirmed seat, the first waitlisted attendee is promoted in the same
// transaction.
func (s *Service) Cancel(ctx context.Context, rawToken string) (CancelResult, error) {
	tokenHash := HashToken(rawToken)
	var (
		res       CancelResult
		event     db.Event
		cancelled db.Registration
		promoted  *db.PromoteNextWaitlistedRow
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)

		found, err := q.GetRegistrationByTokenHash(ctx, tokenHash)
		if err != nil {
			return mapNoRows(err)
		}
		// Lock order: event row first, then the registration (same as Register).
		event, err = q.LockEvent(ctx, found.EventID)
		if err != nil {
			return mapNoRows(err)
		}
		// Re-read under lock: a concurrent cancel may have committed meanwhile.
		reg, err := q.LockRegistration(ctx, found.ID)
		if err != nil {
			return mapNoRows(err)
		}
		if reg.Status == StatusCancelled {
			return ErrAlreadyCancelled
		}
		if err := q.MarkCancelled(ctx, reg.ID); err != nil {
			return err
		}
		cancelled = reg

		res = CancelResult{EventID: event.ID, PreviousStatus: reg.Status, Status: StatusCancelled}
		if reg.Status != StatusConfirmed {
			return nil
		}
		row, err := q.PromoteNextWaitlisted(ctx, event.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // waitlist empty; the seat simply becomes free
			}
			return err
		}
		promoted = &row
		res.Promoted = true
		return nil
	})
	if err != nil {
		return CancelResult{}, err
	}
	if s.mailer != nil {
		eventURL := fmt.Sprintf("%s/events/%s", s.publicURL, event.ID)
		if err := s.mailer.SendCancellation(ctx, mailer.CancellationEmail{
			To:             cancelled.Email,
			Name:           cancelled.Name,
			EventTitle:     event.Title,
			StartsAt:       event.StartsAt,
			EventURL:       eventURL,
			PreviousStatus: res.PreviousStatus,
		}); err != nil && s.logger != nil {
			s.logger.Warn("failed to send cancellation email", "event_id", event.ID, "err", err)
		}
		if promoted != nil {
			if err := s.mailer.SendPromotion(ctx, mailer.PromotionEmail{
				To:         promoted.Email,
				Name:       promoted.Name,
				EventTitle: event.Title,
				StartsAt:   event.StartsAt,
				EventURL:   eventURL,
			}); err != nil && s.logger != nil {
				s.logger.Warn("failed to send promotion email", "event_id", event.ID, "err", err)
			}
		}
	}
	return res, nil
}

func summarize(e db.Event, confirmed, waitlisted int) EventSummary {
	return EventSummary{
		ID:             e.ID,
		Title:          e.Title,
		StartsAt:       e.StartsAt,
		Capacity:       int(e.Capacity),
		ConfirmedCount: confirmed,
		WaitlistCount:  waitlisted,
		SeatsLeft:      max(int(e.Capacity)-confirmed, 0),
		CreatedAt:      e.CreatedAt,
	}
}

func mapNoRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func intPtr(n int) *int { return &n }
