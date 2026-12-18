# Seats

A small event signup app: organizers create events with limited capacity, attendees sign up, a full event puts new attendees on a waitlist, and a cancellation automatically promotes the first person on the waitlist.

**Stack:** Go 1.25 (`net/http`, `net/smtp`, `pgx/v5`, `sqlc`) · PostgreSQL 16 · Mailpit (local SMTP inbox) · React 19 + TypeScript (Vite) · Docker Compose.

---

## 1. Run it

```bash
docker compose up
```

This pulls the prebuilt multi-arch (`amd64`/`arm64`) image `tuoitho/seats:latest` from Docker Hub so there is no build step. To build locally from source instead, run `docker compose up --build`.

- **App:** http://localhost:8080 (schema is applied and demo data is seeded automatically on first start)
- **Mailpit inbox (emails):** http://localhost:8025 (captures signup confirmations, cancel links, cancellation receipts, and automatic waitlist promotion emails)

To reset all data: `docker compose down -v`.

### Seed data

| Event | Capacity | State | Try |
| --- | --- | --- | --- |
| Go Concurrency Workshop | 5 | 2 confirmed | Normal signup |
| Design Systems Meetup | 2 | 1 confirmed | Sign up twice: 1st is confirmed, 2nd is waitlisted #1 |
| Distributed Systems Roundtable | 2 | 2 confirmed + 2 waitlisted | Cancel a confirmed attendee and watch waitlist #1 get promoted |

Seeded attendees have fixed, demo-only cancel links (also printed in the `app` logs):

- http://localhost:8080/cancel/demo-roundtable-barbara (confirmed → promotes Edsger)
- http://localhost:8080/cancel/demo-roundtable-leslie (confirmed)
- http://localhost:8080/cancel/demo-roundtable-edsger (waitlisted #1)
- http://localhost:8080/cancel/demo-roundtable-margaret (waitlisted #2)
- http://localhost:8080/cancel/demo-meetup-grace, http://localhost:8080/cancel/demo-workshop-ada, http://localhost:8080/cancel/demo-workshop-alan

Seeding only runs when `SEED_DEMO_DATA=true` and the `events` table is empty.

### Run the tests

The tests are integration tests against a real PostgreSQL:

```bash
docker compose --profile test run --rm test
```

Or with Go installed locally, against the compose database (exposed on host port 5433):

```bash
docker compose up -d db
cd backend
TEST_DATABASE_URL="postgres://seats:seats@localhost:5433/seats?sslmode=disable" go test -count=1 ./...
```

Without `TEST_DATABASE_URL` the database tests are skipped, not failed.

### Local development (hot reload)

```bash
docker compose up -d db mailpit
cd backend && DATABASE_URL="postgres://seats:seats@localhost:5433/seats?sslmode=disable" SMTP_ADDR="localhost:1025" SEED_DEMO_DATA=true go run ./cmd/server
cd frontend && npm install && npm run dev     # http://localhost:5173, proxies /api to :8080
```

After changing SQL in `backend/internal/queries`, regenerate with `sqlc generate` (in `backend/`).

---

## 2. Assumptions

- **No accounts.** Anyone can create an event, and anyone can sign up. Organizer authentication was out of scope for 3 hours.
- **Cancelling = holding the cancel link.** Each signup gets a secret, unguessable cancel link delivered by email (captured locally in Mailpit at http://localhost:8025) and also displayed once on the confirmation screen for quick testing.
- **One active signup per email per event**, compared case-insensitively after trimming. After cancelling, the same email can sign up again and goes to the back of the queue.
- **Attendee names are public** on the event page (the brief asks for the attendee list and waitlist). Emails are never returned by any public endpoint.
- **Capacity is fixed** after creation. No editing or deleting events.
- **Signups close when the event starts.** Cancelling stays possible (the brief does not restrict it), so a late cancellation can still promote someone.
- **The waitlist is unbounded** and strictly first-come, first-served. Promotion is immediate and automatic; there is no "offer and accept" step.
- **Times** are stored as UTC instants and displayed in the viewer's local time zone. The create form takes the organizer's local time.
- **Limits:** title 1–200 characters, name 1–120, email ≤ 254, capacity 1–100 000, event date must be in the future.

---

## 3. Key decisions and trade-offs

**Correctness under concurrency is the core of this problem.** "Last seat" and "cancel then promote" are classic race conditions, so most of the design effort went there.

- **One row lock per event (`SELECT … FROM events WHERE id = $1 FOR UPDATE`).** Every signup and cancellation runs in a transaction that first locks the event row, then counts and writes. Operations on the same event are serialized, different events still run in parallel. The lock order is always *event row, then registration row*, so signup and cancel cannot deadlock.
  - *Alternatives considered:* `SERIALIZABLE` isolation requires retry loops on every write; an optimistic counter column plus version checks is more code and more ways to get it wrong. At the scale of an event signup app, serializing per event costs nothing noticeable.
- **FIFO order uses the `BIGSERIAL` id, not `created_at`.** Rows for one event are inserted while holding that event's lock, so the sequence value reflects the real signup order. `created_at DEFAULT now()` is the *transaction start* time, which can be earlier than that of a signup that already committed. See AI usage notes; a test catches this.
- **Double-cancel safety.** Cancel re-reads the registration *under the lock* and refuses if it is already cancelled. Without this, two concurrent clicks on the same link would both "free" the seat and promote two people.
- **Counts are computed, not stored.** `seats_left` is derived from `COUNT(*)` of confirmed rows, so there is no counter that can drift from reality. Indexed by `(event_id, status, id)`.
- **Cancel tokens:** 32 random bytes (base64url), only the SHA-256 hash is stored. A database leak does not expose working cancel links. Responses carrying tokens are `Cache-Control: no-store`, every page sends `Referrer-Policy: no-referrer` (the token is in the URL), and cancel paths are redacted from error logs.
- **Cancel is two steps: `GET` preview, then `POST` confirm.** Email clients and link scanners prefetch `GET` links; a one-click `GET` cancel would cancel people by accident.
- **The cancel response does not say *who* was promoted**, only that someone was, to avoid leaking another attendee's details.
- **Validation lives in the service layer** (and in DB `CHECK` constraints as a backstop), so the rules hold whichever transport calls them. Unknown JSON fields are rejected, and bodies are capped at 64 KB.
- **sqlc instead of an ORM:** the SQL that matters (`FOR UPDATE`, the promotion `UPDATE … WHERE id = (SELECT … LIMIT 1)`) stays visible and reviewable, with typed Go code generated from it.
- **Transactional Outbox for reliable email delivery (Mailpit + `net/smtp`).** Signup confirmation/waitlist emails, cancellation receipts, and automatic waitlist promotion notices are enqueued into `email_outbox` **inside the same database transaction** as the booking or promotion. A background worker (`internal/outbox`) claims due rows via `FOR UPDATE SKIP LOCKED` with a 30s lease (using PostgreSQL's own `now()` to avoid app-vs-DB clock skew), sends over SMTP outside any DB lock, retries with exponential backoff (`2s, 4s, 8s, 16s`) up to 5 attempts if SMTP is down or the process crashes, and **scrubs `payload`** once delivered so raw cancel links do not remain stored in the database.
- **Three containers (db + mailpit + app):** the Go binary serves both `/api` and the built React app (one origin, no CORS), while Mailpit provides a zero-config local SMTP inbox on `:8025`.
- **Schema migration** is a single idempotent SQL file applied at startup. Fine for one version of the schema; a real project would use versioned migrations (goose / migrate).

### Tests, and why these

All of them run against real PostgreSQL, because the bugs that matter here live in transactions and locks, which a mock cannot reproduce. I checked that they catch real bugs by deliberately breaking the code: removing `FOR UPDATE`, removing the "already cancelled" re-check, and switching FIFO order back to `created_at` each make a test fail.

| Test | Why it matters |
| --- | --- |
| `TestRegister_ConcurrentSignupsNeverOverbook` | 20 simultaneous signups for 5 seats: exactly 5 confirmed, waitlist positions exactly 1..15. Without the lock this confirmed 10 people. |
| `TestCancelAndSignupRace_WaitlistKeepsPriority` | A cancel racing a new signup: the freed seat must go to waitlist #1, never to the newcomer. |
| `TestCancelTwice_Concurrent/Sequential_PromotesOnlyOnce` | Double clicks or replayed links must promote exactly one person. |
| `TestCancelConfirmed_PromotesFirstWaitlisted`, `TestCancelWaitlisted_DoesNotPromote`, `…WithEmptyWaitlistFreesSeat` | The core business rules from the brief, including the waitlist shifting up. |
| `TestRegister_FillsCapacityThenWaitlistsInOrder` | Capacity boundary and position numbering. |
| `TestRegister_DuplicateEmailRejectedThenAllowedAfterCancel` | Case-insensitive duplicates rejected; re-signup after cancelling goes to the back. |
| `TestOutbox_EnqueuesAtomicallyAndDeliversSignupCancelPromotion` | Verifies signup, cancel, and promotion rows enqueue inside the booking transaction (duplicate conflicts roll back cleanly), deliver to the right recipients, and scrub raw cancel links once sent. |
| `TestWorker_RetriesAfterSMTPOutageAndScrubsPayload`, `…DeadLetters…`, `…RecoversExpiredLeaseAfterCrash`, `…ConcurrentWorkersSkipLockedDeliverOnce` | Verifies at-least-once outbox behavior: exponential backoff retry on SMTP failure, dead-lettering after max attempts, crash lease recovery, and zero duplicate sends across 8 concurrent workers. |
| `TestEventPage_DoesNotExposeEmailsOrTokens` (HTTP) | Privacy boundary: public responses contain names only. |
| `TestCancelFlow_PreviewIsReadOnly…` (HTTP) | `GET` never mutates; second `POST` returns 409. |
| `TestInvalidPayloads_Return400`, `TestErrors_NotFoundAndConflict` (HTTP) | Bad input is rejected with field errors and causes no writes. |

The frontend has no automated tests; it is a thin client over the API, and the invariants are enforced and tested on the server.

---

## 4. Not done / next steps

- **Production email provider** (SMTP TLS/auth, DKIM/SPF, provider bounce webhooks, and admin replay for dead-lettered `failed` outbox rows) to replace local Mailpit capture.
- **Abuse protection:** rate limiting and email verification on signup. Right now anyone can sign up any email address, or fill a waitlist with fake entries.
- **Organizer accounts**, an organizer view with attendee emails, editing/deleting events, and changing capacity (raising it should promote from the waitlist in the same transaction).
- **Versioned migrations** and a proper config layer.
- **Frontend tests** (component tests plus a Playwright end-to-end run of signup → waitlist → cancel → promotion).
- Pagination for the events list, and live updates of seats left (polling or SSE).

---

## 5. Time spent

_TODO: fill in the real time spent._

---

## 6. AI usage notes

_TODO: review and adapt these notes so they describe your own experience._

1. **FIFO ordering by `(created_at, id)` was wrong.** The AI-drafted design ordered the waitlist by `created_at` with `id` as a tie-breaker, and the generated code computed positions the same way. It looks right, but `created_at DEFAULT now()` is the transaction's start time, not the moment it got the event lock. A signup whose transaction began earlier but waited for the lock ends up *ahead* of someone who has already committed and been told their position, so positions repeat and people can jump the queue. I switched the queue key to the `BIGSERIAL` id, which is assigned while the event lock is held, and added a concurrency test. Switching the code back to `created_at` makes that test fail with positions like `[1 1 3 4 4 4 5 …]`.
2. **Test isolation by truncating tables would have been flaky.** The first suggestion was to truncate tables before each test. `go test ./...` runs packages in parallel processes, so the `service` and `httpapi` tests would have truncated each other's data mid-run. Instead, each test package uses its own PostgreSQL schema, recreated per test.
3. **Unnecessary `pgcrypto` extension.** The suggested schema started with `CREATE EXTENSION pgcrypto` for `gen_random_uuid()`, which has been built into PostgreSQL since version 13. I removed it: one less privilege the database user needs.

**What I didn't trust and checked myself:**
- That the tests really exercise the races: I broke the locking and the double-cancel check on purpose and confirmed the tests fail (removing `FOR UPDATE` gave 10 confirmed attendees for 5 seats).
- That public responses never leak emails or tokens: a test checks this, and I read the raw JSON.
- That `GET` on a cancel link never changes state, and that tokens are stored hashed only.

---

## 7. Part 1 answers

_TODO: add your answers to Part 1._

---

## Project layout

```text
backend/
  cmd/server/          HTTP server: migrations, demo seed, API + static SPA
  internal/mailer/     Multipart (text + HTML) SMTP mailer for Mailpit
  internal/outbox/     Transactional outbox worker (SKIP LOCKED, lease, backoff) + tests
  internal/migrations/ Embedded idempotent schema
  internal/queries/    SQL for sqlc  →  internal/db/ (generated)
  internal/service/    Signup / waitlist / cancel rules + integration tests
  internal/httpapi/    JSON handlers, error mapping, security headers + HTTP tests
  internal/seed/       Demo data
  internal/testdb/     Per-package isolated test schemas
frontend/src/
  api/client.ts        Typed API client
  pages/               Events list + create, event page + signup, cancel confirmation
design.md              Initial technical design
```
