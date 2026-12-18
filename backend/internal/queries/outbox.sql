-- name: EnqueueEmail :one
INSERT INTO email_outbox (kind, recipient_email, payload)
VALUES ($1, $2, $3)
RETURNING id;

-- name: ClaimOutboxBatch :many
-- Claims due pending messages with a lease using FOR UPDATE SKIP LOCKED so
-- concurrent workers never block each other and no DB lock is held during
-- SMTP I/O. Passing as_of = NULL (production default) uses PostgreSQL's own
-- clock so app-vs-DB clock skew can never delay newly enqueued rows.
UPDATE email_outbox
SET next_attempt_at = COALESCE(sqlc.narg(as_of)::timestamptz, now()) + make_interval(secs => sqlc.arg(lease_secs)::double precision),
    attempts = attempts + 1
WHERE id IN (
    SELECT o.id FROM email_outbox o
    WHERE o.status = 'pending'
      AND o.next_attempt_at <= COALESCE(sqlc.narg(as_of)::timestamptz, now())
    ORDER BY o.next_attempt_at ASC, o.id ASC
    LIMIT sqlc.arg(batch_limit)
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: MarkOutboxSent :exec
-- Scrubs payload after delivery so raw cancel links do not remain persisted.
UPDATE email_outbox
SET status = 'sent',
    sent_at = now(),
    last_error = NULL,
    payload = '{}'::jsonb
WHERE id = $1 AND status = 'pending';

-- name: RescheduleOutbox :exec
UPDATE email_outbox
SET next_attempt_at = COALESCE(sqlc.narg(as_of)::timestamptz, now()) + make_interval(secs => sqlc.arg(delay_secs)::double precision),
    last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id) AND status = 'pending';

-- name: MarkOutboxFailed :exec
-- Terminal failure after exhausting retries; scrubs payload for token hygiene.
UPDATE email_outbox
SET status = 'failed',
    last_error = $2,
    payload = '{}'::jsonb
WHERE id = $1 AND status = 'pending';
