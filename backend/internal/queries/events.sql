-- name: CreateEvent :one
INSERT INTO events (title, starts_at, capacity)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetEvent :one
SELECT * FROM events
WHERE id = $1;

-- name: LockEvent :one
-- Serializes every signup/cancel for one event. Always taken before any
-- registrations row lock to keep a single lock order (deadlock-free).
SELECT * FROM events
WHERE id = $1
FOR UPDATE;

-- name: CountEvents :one
SELECT COUNT(*)::int FROM events;

-- name: ListEventsWithCounts :many
SELECT
    e.id,
    e.title,
    e.starts_at,
    e.capacity,
    e.created_at,
    (COUNT(r.id) FILTER (WHERE r.status = 'confirmed'))::int  AS confirmed_count,
    (COUNT(r.id) FILTER (WHERE r.status = 'waitlisted'))::int AS waitlist_count
FROM events e
LEFT JOIN registrations r ON r.event_id = e.id
GROUP BY e.id
ORDER BY e.starts_at ASC, e.id ASC;
