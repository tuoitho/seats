# Seats — Technical Design

## 1. Intent & Constraints
Build **Seats**, a small, reliable event signup & waitlist app for a 3-hour take-home project.

- **Core flows:** Create event (`title`, `starts_at`, `capacity`) → View event page (`details`, `seats_left`, `attendees`, `waitlist`) → Sign up (`name`, `email` → confirmed or waitlisted with position, plus email with cancel link) → Cancel via personal cancel link/token (automatically promotes waitlist #1 and emails them when a confirmed attendee cancels).
- **Hard constraints:**
  - Tech stack: **Go + sqlc + PostgreSQL + React + TypeScript + Mailpit (local SMTP)**.
  - Cancellation via **cancel token / link** (no full auth system).
  - Focus on correctness, concurrency safety, security hygiene, clean tests, polished UI, and clear documentation.
  - **One-command startup:** `docker compose up --build` (includes schema migration, seed data, and local Mailpit inbox).
  - **Readable Git history** with logical commits.

### Non-Goals
- User authentication / organizer login / RBAC.
- Production email provider integration / DKIM / SPF (local SMTP via **Mailpit** captures and previews all real transactional emails).
- Event editing, deletion, or capacity updates.
- Real-time WebSockets / push notifications (standard HTTP fetch/refresh is sufficient).

---

## 2. Architecture & Repository Structure

Single clean Git repo packaged into **3 Docker containers**:
- `db` (`postgres:16-alpine`): relational store and transactional locking.
- `mailpit` (`axllent/mailpit`): local SMTP server (`:1025`) and web inbox (`http://localhost:8025`) for inspecting signup, cancellation, and waitlist promotion emails.
- `app`: multi-stage Go binary serving both `/api/*` and the built React SPA static files on `http://localhost:8080`.

- **Why Go serves the SPA directly (no separate Nginx container)?** Zero CORS issues in Docker, single URL (`http://localhost:8080`), faster startup, fewer config files, while still supporting independent Vite dev server (`npm run dev` with `/api` proxy) during local development.

```text
.
├── backend/
│   ├── cmd/server/main.go          # HTTP server, migration + seed runner, SMTP wiring, SPA handler
│   ├── internal/
│   │   ├── db/                     # sqlc-generated Go code (pgx/v5)
│   │   ├── migrations/001_init.sql # Embedded idempotent SQL schema
│   │   ├── queries/                # sqlc .sql query files
│   │   ├── mailer/mailer.go        # Stdlib net/smtp multipart (text + HTML) emailer for Mailpit
│   │   ├── seed/seed.go            # Idempotent demo seed data
│   │   ├── service/                # Core booking/waitlist domain logic + Postgres integration tests
│   │   ├── httpapi/                # net/http handlers, validation, security headers + HTTP tests
│   │   └── testdb/                 # Per-package isolated Postgres test schemas
│   ├── sqlc.yaml
│   └── go.mod
├── frontend/
│   ├── src/
│   │   ├── api/client.ts           # Typed API client
│   │   ├── icons.tsx               # Consistent 24x24 Lucide-style SVG icon set
│   │   ├── format.ts               # Local date/time, date stubs, initials helpers
│   │   ├── errors.tsx              # Accessible alert & field error components
│   │   ├── pages/
│   │   │   ├── EventsPage.tsx      # Hero metrics, ticket event cards, Create event form
│   │   │   ├── EventDetailPage.tsx # Seat visualizer, attendees & waitlist, signup / confirmation ticket
│   │   │   └── CancelPage.tsx      # 2-step perforated cancellation pass
│   │   ├── styles.css              # Swiss Editorial Ticket design tokens & responsive layout
│   │   └── App.tsx
│   ├── package.json
│   └── vite.config.ts
├── Dockerfile                      # Multi-stage: build React -> build Go -> alpine runtime
├── docker-compose.yml              # postgres:16-alpine + axllent/mailpit + app (+ test profile)
└── README.md                       # Setup, assumptions, trade-offs, AI usage notes, Part 1
```

---

## 3. Data Model (`001_init.sql`)

```sql
-- gen_random_uuid() is built into PostgreSQL 13+, so no extension is required.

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
CREATE INDEX IF NOT EXISTS idx_registrations_event_status_id
    ON registrations (event_id, status, id);
```

### Key Modeling Decisions
- **UUID for `events.id`, `BIGSERIAL` for `registrations.id`**: UUIDs prevent trivial enumeration of event URLs. Because rows for one event are inserted while holding that event's row lock, `BIGSERIAL id` reflects the exact serialized signup order and serves as the deterministic FIFO key (unlike `created_at DEFAULT now()`, which records transaction start time and can invert order under contention).
- **Email normalization**: `strings.ToLower(strings.TrimSpace(email))` before persistence so `Alice@Test.com` and `alice@test.com` collide properly on the partial unique index.
- **Hashed cancel tokens**: Generate 32 random bytes (`crypto/rand`), base64url encode for the user link, store only `SHA-256` hash in `cancel_token_hash`. Raw tokens are never stored in DB or exposed in public endpoints.

---

## 4. Concurrency, Invariants & Email Dispatch

All capacity checks, inserts, cancellations, and promotions execute inside a `pgx` transaction with **strict lock ordering (`events` row first → `registrations` row)**. Transactional emails are dispatched via SMTP **after** the transaction commits, with a bounded timeout (3s), so SMTP I/O never holds database locks and mail server errors never roll back a committed booking.

### `Register(eventID, name, email)`
1. `BEGIN` tx.
2. `SELECT * FROM events WHERE id = $1 FOR UPDATE` → locks the event row, serializing concurrent signups and cancellations for this event (other events run in parallel). If not found → `404`. If event already started → `409`.
3. `COUNT(*)` where `event_id = $1 AND status = 'confirmed'`.
4. `status = 'confirmed'` if `confirmed < capacity`, else `'waitlisted'`.
5. Insert registration with `cancel_token_hash`. Postgres unique violation (`23505`) on `uq_registrations_active_email` → `409 Conflict`.
6. If `waitlisted`, compute 1-based `waitlist_position` via `COUNT(*)` where `status = 'waitlisted' AND id <= $id`.
7. `COMMIT`.
8. Post-commit: send confirmation or waitlist email (with private cancel link) via Mailpit/SMTP. Return registration summary + one-time `cancel_token` / `cancel_path`.

### `Cancel(rawToken)`
1. Compute `tokenHash = sha256(rawToken)`.
2. `BEGIN` tx.
3. Read registration via `cancel_token_hash` (not found → `404`).
4. Lock parent event row first: `SELECT * FROM events WHERE id = $1 FOR UPDATE` (matches `Register` lock order → **deadlock-free**).
5. Re-read & lock the registration row (`FOR UPDATE`). If `status == 'cancelled'` → return `ErrAlreadyCancelled` (`409 Conflict`) — **prevents double-cancel from promoting a second waitlist attendee**.
6. Update registration `status = 'cancelled', cancelled_at = now()`.
7. **Only if previous status was `'confirmed'`**:
   - Atomically promote first waitlisted attendee: `UPDATE registrations SET status = 'confirmed', promoted_at = now() WHERE id = (SELECT id FROM registrations WHERE event_id = $1 AND status = 'waitlisted' ORDER BY id ASC LIMIT 1) RETURNING id, name, email`.
8. `COMMIT`.
9. Post-commit: send cancellation email to the canceller and, if someone was promoted, send a promotion email to the newly confirmed attendee.
10. Return `{ event_id, previous_status, status: "cancelled", promoted: bool }` (does not leak the promoted attendee's PII to the canceller).

---

## 5. REST API Contract

| Method & Path | Purpose | Notable Behavior / Security |
| :--- | :--- | :--- |
| `GET /healthz` | Healthcheck | Verifies DB connectivity (`pgxpool.Ping`). |
| `GET /api/events` | List events | Ordered by `starts_at ASC, id ASC`; includes `confirmed_count`, `waitlist_count`, `seats_left`. |
| `POST /api/events` | Create event | Validates `title` (1–200 chars), `starts_at` (RFC3339, future), `capacity` (`1..100000`). |
| `GET /api/events/{id}` | Event page data | Repeatable-read snapshot returning event details, `seats_left`, `attendees` (`id, name, joined_at`), `waitlist` (`id, name, position, joined_at`). **No emails or tokens returned.** |
| `POST /api/events/{id}/registrations` | Sign up | Validates `name` & `email`. Returns `201` with `status`, `waitlist_position`, `cancel_token`, `cancel_path` (`Cache-Control: no-store`). Sends email via Mailpit. Returns `409` on duplicate active email or started event. |
| `GET /api/cancellations/{token}` | Preview cancel | Read-only lookup for cancel confirmation screen (`event_id`, `event_title`, `starts_at`, `name`, `status`, `waitlist_position`). Never mutates on GET. |
| `POST /api/cancellations/{token}` | Confirm cancel | Executes atomic cancel + optional auto-promotion + post-commit emails. Returns `409` if already cancelled, `404` if invalid token. |

---

## 6. Frontend UX & Visual System (Swiss Editorial Ticket)

Built around a **Swiss Modernism 2.0 + Tactile Event Ticket** visual language:
- **Palette:** Warm editorial paper (`#F7F5F0`), crisp white surfaces (`#FFFFFF`), deep charcoal ink (`#141413`), stone secondary text (`#57534E`), Swiss International Vermilion accent (`#C23B1A`, 5.33:1 contrast on white), Forest Emerald (`#15693E`) for open/confirmed states, Warm Ochre (`#9A4D00`) for full/waitlisted states.
- **Typography:** `Space Grotesk` (display/headings), `DM Sans` (body/UI), `JetBrains Mono` (tabular seat counts, date stubs, queue positions `#01`, cancel tokens).
- **Icons & Accessibility:** Consistent 24x24 SVG icon set (`src/icons.tsx`, zero emoji UI icons), visible `:focus-visible` rings, `prefers-reduced-motion` support, responsive across mobile (`375px`) to desktop (`1440px`).

### Views
1. **Events List (`/`)**:
   - Editorial hero with live derived metrics (`Upcoming`, `Open seats`, `Waitlisted`).
   - Horizontal **Ticket Cards** with monospace Date Stubs (`DEC 26`), occupancy progress bars, and status badges.
   - Sticky **Host an event** form with quick capacity presets (`5`, `10`, `25`, `50`).
2. **Event Detail (`/events/:id`)**:
   - Banner with Date Stub, live occupancy badge, and a visual **Seat Map** (individual open/taken seat tiles for capacities ≤ 24, smooth progress bar for larger events).
   - Two clear rosters: **Confirmed attendees** (initials avatars + join date) and **Waitlist queue** (`#01`, `#02` with a `Next up` indicator on `#1`).
   - Sticky **Claim a seat / Join the waitlist** card that transitions into a perforated **Confirmation Ticket** showing status, email notice, and copyable private cancel link.
3. **Cancel Confirmation (`/cancel/:token`)**:
   - Perforated **Cancellation Pass** displaying read-only preview (`GET /api/cancellations/{token}`) and explicit **"Confirm cancellation"** button.
   - Clean handling for already-cancelled tokens and post-cancel summary with return link to the event.

---

## 7. Seed Data Strategy
Idempotent seed runs automatically on server startup when `SEED_DEMO_DATA=true` and `events` table is empty, creating **3 events** at relative future dates:
1. **Go Concurrency Workshop** (`capacity: 5`, 2 confirmed) → test normal confirmed signup.
2. **Design Systems Meetup** (`capacity: 2`, 1 confirmed) → 1 seat left; sign up once to fill, sign up again to join waitlist #1.
3. **Distributed Systems Roundtable** (`capacity: 2`, 2 confirmed + 2 waitlisted) → full event ready to test auto-promotion immediately (cancelling Barbara promotes Edsger and sends both emails to Mailpit).

Seeded attendees use deterministic dev-only cancel tokens printed to startup logs and documented in `README.md`.

---

## 8. Testing Strategy (High-Signal, Real Postgres)

Run Go integration tests directly against Postgres (per-package isolated schemas recreated per test so `go test ./...` runs packages in parallel safely):

1. **Capacity & Waitlist Positioning**: Filling an event to capacity confirms exact `N` attendees; subsequent signups are waitlisted with positions `1, 2, 3`.
2. **FIFO Auto-Promotion**: Confirmed attendee cancels → Waitlist #1 promoted to confirmed, Waitlist #2 shifts to #1.
3. **Waitlisted Cancellation**: Waitlisted attendee cancels → confirmed count unchanged, no promotion triggered, subsequent waitlist positions shift cleanly.
4. **Double-Cancel Safety**: Cancelling the same token twice (sequentially and concurrently) returns `ErrAlreadyCancelled` and **never** promotes a second waitlisted person.
5. **Duplicate Email & Re-Signup**: Case-insensitive/whitespace-trimmed duplicate active email returns `ErrAlreadyRegistered`; cancelling then signing up again succeeds at the back of the queue.
6. **Concurrency Race Tests**:
   - 20 concurrent signups against `capacity = 5` → strictly 5 confirmed, 15 waitlisted, contiguous positions `1..15`.
   - Concurrent confirmed-cancel + new signup while waitlist has attendees → waitlist #1 is promoted (new signup cannot jump the queue), confirmed count remains equal to capacity.
7. **Email Dispatch Resilience**: Signup, cancellation, and waitlist promotion dispatch the right emails post-commit; SMTP errors do not roll back committed registrations.
8. **HTTP & Privacy Boundary Tests**: Public event response contains no email/token fields; invalid payloads return `400`; `GET /api/cancellations/{token}` does not mutate state.
