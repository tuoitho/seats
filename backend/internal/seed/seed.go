// Package seed inserts demo data into an empty database.
package seed

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"seats/internal/db"
	"seats/internal/service"
)

type attendee struct {
	name, email, status, token string
}

type demoEvent struct {
	title     string
	startsIn  time.Duration
	capacity  int32
	attendees []attendee
}

// Demo cancel tokens are deterministic so reviewers can try cancellation and
// auto-promotion right away. They are only created by this demo seed, which
// must not be enabled in production.
var demoEvents = []demoEvent{
	{
		title: "Go Concurrency Workshop", startsIn: 7 * 24 * time.Hour, capacity: 5,
		attendees: []attendee{
			{"Ada Lovelace", "ada@example.com", service.StatusConfirmed, "demo-workshop-ada"},
			{"Alan Turing", "alan@example.com", service.StatusConfirmed, "demo-workshop-alan"},
		},
	},
	{
		title: "Design Systems Meetup", startsIn: 14 * 24 * time.Hour, capacity: 2,
		attendees: []attendee{
			{"Grace Hopper", "grace@example.com", service.StatusConfirmed, "demo-meetup-grace"},
		},
	},
	{
		title: "Distributed Systems Roundtable", startsIn: 21 * 24 * time.Hour, capacity: 2,
		attendees: []attendee{
			{"Barbara Liskov", "barbara@example.com", service.StatusConfirmed, "demo-roundtable-barbara"},
			{"Leslie Lamport", "leslie@example.com", service.StatusConfirmed, "demo-roundtable-leslie"},
			{"Edsger Dijkstra", "edsger@example.com", service.StatusWaitlisted, "demo-roundtable-edsger"},
			{"Margaret Hamilton", "margaret@example.com", service.StatusWaitlisted, "demo-roundtable-margaret"},
		},
	},
}

// Run seeds demo events if the events table is empty. publicURL is used only
// to print ready-to-open cancel links.
func Run(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger, publicURL string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Serialize concurrent seeders (e.g. two app replicas starting together).
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(424242)"); err != nil {
			return err
		}
		q := db.New(tx)
		n, err := q.CountEvents(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			logger.Info("seed skipped: events already exist")
			return nil
		}

		now := time.Now().UTC().Truncate(time.Hour)
		for _, de := range demoEvents {
			e, err := q.CreateEvent(ctx, db.CreateEventParams{
				Title: de.title, StartsAt: now.Add(de.startsIn).Add(18 * time.Hour), Capacity: de.capacity,
			})
			if err != nil {
				return fmt.Errorf("seed event %q: %w", de.title, err)
			}
			for _, a := range de.attendees {
				if _, err := q.CreateRegistration(ctx, db.CreateRegistrationParams{
					EventID: e.ID, Name: a.name, Email: a.email, Status: a.status,
					CancelTokenHash: service.HashToken(a.token),
				}); err != nil {
					return fmt.Errorf("seed attendee %q: %w", a.name, err)
				}
				logger.Info("seeded attendee", "event", de.title, "name", a.name, "status", a.status,
					"cancel_url", publicURL+"/cancel/"+a.token)
			}
		}
		logger.Info("seeded demo events", "count", len(demoEvents))
		return nil
	})
}
