-- Idempotent schema; applied automatically on server startup.
-- gen_random_uuid() is built into PostgreSQL 13+, so no extension is required.

CREATE TABLE IF NOT EXISTS events (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title       TEXT NOT NULL CHECK (char_length(trim(title)) BETWEEN 1 AND 200),
    starts_at   TIMESTAMPTZ NOT NULL,
    capacity    INTEGER NOT NULL CHECK (capacity >= 1),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS registrations (
    -- id doubles as the FIFO queue key: rows for one event are inserted while
    -- holding that event's row lock, so id order equals signup order.
    id                BIGSERIAL PRIMARY KEY,
    event_id          UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    name              TEXT NOT NULL CHECK (char_length(trim(name)) BETWEEN 1 AND 120),
    email             TEXT NOT NULL,
    status            TEXT NOT NULL CHECK (status IN ('confirmed', 'waitlisted', 'cancelled')),
    cancel_token_hash TEXT NOT NULL UNIQUE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    promoted_at       TIMESTAMPTZ,
    cancelled_at      TIMESTAMPTZ
);

-- One active signup per email per event; re-signup is allowed after cancelling.
CREATE UNIQUE INDEX IF NOT EXISTS uq_registrations_active_email
    ON registrations (event_id, email)
    WHERE status IN ('confirmed', 'waitlisted');

-- Confirmed counts, attendee list and FIFO waitlist ordering.
CREATE INDEX IF NOT EXISTS idx_registrations_event_status_id
    ON registrations (event_id, status, id);
