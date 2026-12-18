-- name: CountConfirmed :one
SELECT COUNT(*)::int FROM registrations
WHERE event_id = $1 AND status = 'confirmed';

-- name: CreateRegistration :one
INSERT INTO registrations (event_id, name, email, status, cancel_token_hash)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: WaitlistPosition :one
-- 1-based position of a waitlisted registration within its event's queue.
SELECT COUNT(*)::int FROM registrations
WHERE event_id = $1 AND status = 'waitlisted' AND id <= $2;

-- name: ListActiveRegistrations :many
SELECT id, name, status, created_at, promoted_at FROM registrations
WHERE event_id = $1 AND status IN ('confirmed', 'waitlisted')
ORDER BY id ASC;

-- name: GetRegistrationByTokenHash :one
SELECT * FROM registrations
WHERE cancel_token_hash = $1;

-- name: LockRegistration :one
SELECT * FROM registrations
WHERE id = $1
FOR UPDATE;

-- name: MarkCancelled :exec
UPDATE registrations
SET status = 'cancelled', cancelled_at = now()
WHERE id = $1;

-- name: PromoteNextWaitlisted :one
-- Caller must hold the event row lock, which already serializes this.
UPDATE registrations
SET status = 'confirmed', promoted_at = now()
WHERE id = (
    SELECT w.id FROM registrations w
    WHERE w.event_id = $1 AND w.status = 'waitlisted'
    ORDER BY w.id ASC
    LIMIT 1
)
RETURNING id, name, email;
