# Seats — Technical Design

## 1. Intent & Constraints
Build **Seats**, a small, reliable event signup & waitlist app for a 3-hour take-home project.

- **Core flows:** Create event (`title`, `starts_at`, `capacity`) → View event page (`details`, `seats_left`, `attendees`, `waitlist`) → Sign up (`name`, `email` → confirmed or waitlisted with position) → Cancel via personal cancel link/token (automatically promotes waitlist #1 when a confirmed attendee cancels).
- **Hard constraints:**
  - Tech stack: **Go + sqlc + PostgreSQL + React + TypeScript**.
  - Cancellation via **cancel token / link** (no full auth system).
  - **No extra feature** — focus on correctness, concurrency safety, security hygiene, clean tests, and clear documentation.
  - **One-command startup:** `docker compose up --build` (includes schema migration + seed data).
  - **Readable Git history** with logical commits.

### Non-Goals
- User authentication / organizer login / RBAC.
- Real email/SMTP delivery (cancel link is displayed on confirmation screen to simulate email delivery).
- Event editing, deletion, or capacity updates.
- Real-time WebSockets / push notifications (standard HTTP fetch/refresh is sufficient).

---

## 2. Architecture & Repository Structure

Single clean Git repo (`seats/`) with separated `backend/` and `frontend/`, packaged into **2 Docker containers** (`db` + `app`, where the Go server serves both `/api/*` and the built React SPA static files).

- **Why 2 containers instead of 3 (no separate Nginx container)?** Zero CORS issues in Docker, single URL (`http://localhost:8080`), faster startup, fewer config files, while still supporting independent Vite dev server (`npm run dev` with `/api` proxy) during local development.

```text
seats/
├── backend/
│   ├── cmd/server/main.go          # HTTP server, migration + seed runner, SPA static handler
│   ├── internal/
│   │   ├── db/                     # sqlc-generated Go code (pgx/v5)
│   │   ├── migrations/001_init.sql # Embedded SQL schema
│   │   ├── queries/                # sqlc .sql query files
│   │   ├── seed/seed.go            # Idempotent demo seed data
│   │   ├── service/                # Core booking/waitlist domain logic + DB tests
│   │   └── httpapi/                # chi/net-http handlers, validation, HTTP tests
│   ├── sqlc.yaml
│   └── go.mod
├── frontend/
│   ├── src/
│   │   ├── api/client.ts           # Typed API client
│   │   ├── pages/
│   │   │   ├── EventsPage.tsx      # List events + Create event form
│   │   │   ├── EventDetailPage.tsx # Event details, signup form, attendees & waitlist
│   │   │   └── CancelPage.tsx      # 2-step cancel confirmation page
│   │   └── App.tsx
│   ├── package.json
│   └── vite.config.ts
├── Dockerfile                      # Multi-stage: build React -> build Go -> alpine runtime
├── docker-compose.yml              # postgres:16-alpine + app
└── README.md                       # Setup, assumptions, trade-offs, AI usage notes, Part 1 placeholder
```

---

## 3. Data Model (`001_init.sql`)

```sql
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS events (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title       TEXT NOT NULL CHECK (char_length(trim(title)) BETWEEN 1 AND 200),
    starts_at   TIMESTAMPTZ NOT NULL,
    capacity    INTEGER NOT NULL CHECK (capacity >= 1),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS registrations (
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

-- Prevent duplicate active signups for the same event, while allowing re-signup after cancel
CREATE UNIQUE INDEX IF NOT EXISTS uq_registrations_active_email
    ON registrations (event_id, email)
    WHERE status IN ('confirmed', 'waitlisted');

-- Fast lookup for confirmed count, attendee list, and deterministic FIFO waitlist ordering
CREATE INDEX IF NOT EXISTS idx_registrations_event_status_order
    ON registrations (event_id, status, created_at ASC, id ASC);
```

### Key Modeling Decisions
- **UUID for `events.id`, `BIGSERIAL` for `registrations.id`**: UUIDs prevent trivial enumeration of event URLs; monotonic `BIGSERIAL` acts as a deterministic tie-breaker `(created_at ASC, id ASC)` for FIFO waitlist ordering when two signups share the same microsecond.
- **Email normalization**: `strings.ToLower(strings.TrimSpace(email))` before persistence so `Alice@Test.com` and `alice@test.com` collide properly on the partial unique index.
- **Hashed cancel tokens**: Generate 32 random bytes (`crypto/rand`), hex/base64url encode for the user link, store only `SHA-256` hash in `cancel_token_hash`. Raw tokens are never stored in DB or exposed in public endpoints.

---

## 4. Concurrency & Invariant Guarantees

All capacity checks, inserts, cancellations, and promotions execute inside a `pgx` transaction with **strict lock ordering (`events` row first → `registrations` row)**:

### `Register(eventID, name, email)`
1. `BEGIN` tx.
2. `SELECT id, capacity FROM events WHERE id = $1 FOR UPDATE` → locks the event row, serializing concurrent signups and cancellations for this event (other events run in parallel). If not found → `404`.
3. `COUNT(*)` where `event_id = $1 AND status = 'confirmed'`.
4. `status = 'confirmed'` if `confirmed < capacity`, else `'waitlisted'`.
5. Insert registration with `cancel_token_hash`. Postgres unique violation (`23505`) on `uq_registrations_active_email` → `409 Conflict`.
6. If `waitlisted`, compute 1-based `waitlist_position` via `COUNT(*)` where `status = 'waitlisted' AND (created_at, id) <= ($created_at, $id)`.
7. `COMMIT`. Return registration summary + one-time `cancel_token` / `cancel_path`.

### `CancelByToken(rawToken)`
1. Compute `tokenHash = sha256(rawToken)`.
2. `BEGIN` tx.
3. Read `event_id` via `cancel_token_hash` (not found → `404`).
4. Lock parent event row first: `SELECT id, capacity FROM events WHERE id = $1 FOR UPDATE` (matches `Register` lock order → **deadlock-free**).
5. Re-read & lock the registration row (`FOR UPDATE`). If `status == 'cancelled'` → return `ErrAlreadyCancelled` (`409 Conflict`) — **prevents double-cancel from promoting a second waitlist attendee**.
6. Update registration `status = 'cancelled', cancelled_at = now()`.
7. **Only if previous status was `'confirmed'`**:
   - Query first waitlisted attendee: `SELECT id FROM registrations WHERE event_id = $1 AND status = 'waitlisted' ORDER BY created_at ASC, id ASC LIMIT 1 FOR UPDATE`.
   - If found, update to `status = 'confirmed', promoted_at = now()`.
8. `COMMIT`. Return `{ event_id, previous_status, status: "cancelled", promoted: bool }` (does not leak promoted attendee's PII to the canceller).

---

## 5. REST API Contract

| Method & Path | Purpose | Notable Behavior / Security |
| :--- | :--- | :--- |
| `GET /healthz` | Healthcheck | Verifies DB connectivity (`pgxpool.Ping`). |
| `GET /api/events` | List events | Ordered by `starts_at ASC`; includes `confirmed_count`, `waitlist_count`, `seats_left`. |
| `POST /api/events` | Create event | Validates `title` (1–200 chars), `starts_at` (RFC3339, future), `capacity` (`>= 1`, `<= 100000`). |
| `GET /api/events/{id}` | Event page data | Returns event details, `seats_left`, `attendees` (`id, name, created_at`), `waitlist` (`id, name, position, created_at`). **No emails or tokens returned.** |
| `POST /api/events/{id}/registrations` | Sign up | Validates `name` & `email`. Returns `201` with `status`, `waitlist_position` (if waitlisted), `cancel_token`, `cancel_path`. Returns `409` on duplicate active email. |
| `GET /api/cancellations/{token}` | Preview cancel | Read-only lookup for cancel confirmation screen (`event_id`, `event_title`, `starts_at`, `name`, `status`, `waitlist_position`). Never mutates on GET. |
| `POST /api/cancellations/{token}` | Confirm cancel | Executes atomic cancel + optional auto-promotion. Returns `409` if already cancelled, `404` if invalid token. |

---

## 6. Frontend UX (Minimal, Clear)

1. **Events List (`/`)**:
   - Grid/list of upcoming events with date/time (formatted in local timezone), `X / Y seats left` (or `Full · N waitlisted` badge).
   - Clean "Create Event" form (title, date/time picker, capacity).
2. **Event Detail (`/events/:id`)**:
   - Header with event details & live seats-left indicator.
   - Sign-up form (`Name`, `Email`).
   - Post-signup confirmation card: clearly states **Confirmed** or **Waitlisted (Position #N)**, displays the **Cancellation Link** with a Copy button and direct link (explicitly noted as simulated email delivery).
   - Two clear lists: **Attendees (Confirmed)** and **Waitlist (#1, #2, ...)** displaying names only (no emails).
3. **Cancel Confirmation (`/cancel/:token`)**:
   - Fetches preview via `GET /api/cancellations/{token}`.
   - Shows event info & attendee status with explicit **"Confirm Cancellation"** button (if already cancelled, shows status message cleanly).
   - After confirming, shows result (including whether a waitlisted person was promoted) + link back to `/events/:id`.

---

## 7. Seed Data Strategy
Idempotent seed runs automatically on server startup when `events` table is empty, creating **3 events** at relative future dates:
1. **Go Concurrency Workshop** (`capacity: 5`, 2 confirmed) → test normal confirmed signup.
2. **Design Systems Meetup** (`capacity: 2`, 1 confirmed) → 1 seat left; sign up once to fill, sign up again to join waitlist #1.
3. **Distributed Systems Roundtable** (`capacity: 2`, 2 confirmed + 2 waitlisted) → full event ready to test auto-promotion immediately.

For quick manual testing of seeded cancellations, the seed script uses deterministic dev-only cancel tokens for the seeded attendees and prints their cancel URLs to startup logs + documents them in `README.md`.

---

## 8. Testing Strategy (High-Signal, Real Postgres)

Run Go integration tests directly against Postgres (isolated test schema/truncated tables per test) because the critical failure modes are transactional and SQL-level:

1. **Capacity & Waitlist Positioning**: Filling an event to capacity confirms exact `N` attendees; subsequent signups are waitlisted with positions `1, 2, 3`.
2. **FIFO Auto-Promotion**: Confirmed attendee cancels → Waitlist #1 promoted to confirmed, Waitlist #2 shifts to #1.
3. **Waitlisted Cancellation**: Waitlisted attendee cancels → confirmed count unchanged, no promotion triggered, subsequent waitlist positions shift cleanly.
4. **Double-Cancel Safety**: Cancelling the same token twice (sequentially and concurrently) returns `ErrAlreadyCancelled` and **never** promotes a second waitlisted person.
5. **Duplicate Email & Re-Signup**: Case-insensitive/whitespace-trimmed duplicate active email returns `ErrAlreadyRegistered`; cancelling then signing up again succeeds at the back of the queue.
6. **Concurrency Race Tests**:
   - 20 concurrent signups against `capacity = 5` → strictly 5 confirmed, 15 waitlisted, contiguous positions `1..15`.
   - Concurrent confirmed-cancel + new signup while waitlist has attendees → waitlist #1 is promoted (new signup cannot jump the queue), confirmed count remains equal to capacity.
7. **HTTP & Privacy Boundary Tests**: Public event response contains no email/token fields; invalid payloads return `400`; `GET /api/cancellations/{token}` does not mutate state.
