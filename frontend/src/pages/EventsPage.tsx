import { FormEvent, useEffect, useRef, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api, EventSummary } from "../api/client";
import { Alert, FieldError, fieldErrors } from "../errors";
import { formatDateStub, formatRelativeTime, formatTime, hasStarted, toLocalInputValue } from "../format";
import { ArrowRightIcon, ClockIcon, PlusIcon, UsersIcon } from "../icons";

const CAPACITY_PRESETS = [5, 10, 25, 50];

export function EventsPage() {
  const [events, setEvents] = useState<EventSummary[] | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);
  const titleInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    api.listEvents().then(setEvents).catch(setLoadError);
  }, []);

  const upcomingCount = events ? events.filter((e) => !hasStarted(e.starts_at)).length : 0;
  const openSeats = events
    ? events.filter((e) => !hasStarted(e.starts_at)).reduce((sum, e) => sum + e.seats_left, 0)
    : 0;
  const totalWaiting = events ? events.reduce((sum, e) => sum + e.waitlist_count, 0) : 0;

  return (
    <>
      <section className="hero">
        <div className="hero-copy">
          <span className="eyebrow">LIVE CAPACITY &amp; AUTOMATIC WAITLIST</span>
          <h1>Reserve a seat, skip the manual list.</h1>
          <p className="hero-sub">
            Every event enforces strict seat capacity. When seats fill up, attendees queue in order and move up the
            moment someone cancels.
          </p>
        </div>

        <div className="hero-metrics" aria-label="Overview">
          <div className="metric">
            <span className="metric-value">{events ? upcomingCount : "—"}</span>
            <span className="metric-label">Upcoming</span>
          </div>
          <div className="metric">
            <span className="metric-value metric-ok">{events ? openSeats : "—"}</span>
            <span className="metric-label">Open seats</span>
          </div>
          <div className="metric">
            <span className="metric-value metric-warn">{events ? totalWaiting : "—"}</span>
            <span className="metric-label">Waitlisted</span>
          </div>
        </div>
      </section>

      <div className="layout-two-col">
        <section aria-labelledby="events-heading">
          <div className="section-head">
            <h2 id="events-heading">Upcoming schedule</h2>
            {events && <span className="mono-chip">{events.length} total</span>}
          </div>

          <Alert error={loadError} />

          {events === null && !loadError && (
            <div className="skeleton-stack" aria-busy="true">
              <div className="skeleton-card" />
              <div className="skeleton-card" />
              <div className="skeleton-card" />
            </div>
          )}

          {events?.length === 0 && (
            <div className="empty-state">
              <p>No events scheduled yet.</p>
              <button
                type="button"
                className="btn btn-secondary"
                onClick={() => titleInputRef.current?.focus()}
              >
                Create the first event
              </button>
            </div>
          )}

          <ul className="event-list">
            {events?.map((event) => (
              <EventTicketCard key={event.id} event={event} />
            ))}
          </ul>
        </section>

        <aside className="sticky-col">
          <CreateEventForm titleInputRef={titleInputRef} />
        </aside>
      </div>
    </>
  );
}

function EventTicketCard({ event }: { event: EventSummary }) {
  const stub = formatDateStub(event.starts_at);
  const started = hasStarted(event.starts_at);
  const ratio = Math.min(100, Math.round((event.confirmed_count / Math.max(event.capacity, 1)) * 100));
  const full = event.seats_left === 0;

  return (
    <li>
      <Link to={`/events/${event.id}`} className={`ticket-card ${started ? "is-started" : ""}`}>
        <div className="date-stub" aria-hidden="true">
          <span className="stub-month">{stub.month}</span>
          <span className="stub-day">{stub.day}</span>
          <span className="stub-weekday">{stub.weekday}</span>
        </div>

        <div className="ticket-body">
          <div className="ticket-top">
            <h3 className="ticket-title">{event.title}</h3>
            <SeatsBadge event={event} />
          </div>

          <div className="ticket-meta">
            <span className="meta-item">
              <ClockIcon size={14} />
              {formatTime(event.starts_at)} · {formatRelativeTime(event.starts_at)}
            </span>
            <span className="meta-item mono">
              <UsersIcon size={14} />
              {event.confirmed_count}/{event.capacity} seated
            </span>
          </div>

          <div className="meter-row">
            <div className="meter-track" aria-hidden="true">
              <div
                className={`meter-fill ${started ? "is-muted" : full ? "is-full" : "is-open"}`}
                style={{ width: `${ratio}%` }}
              />
            </div>
            <span className="ticket-action">
              View <ArrowRightIcon size={14} />
            </span>
          </div>
        </div>
      </Link>
    </li>
  );
}

export function SeatsBadge({ event }: { event: EventSummary }) {
  if (hasStarted(event.starts_at)) {
    return (
      <span className="badge badge-muted">
        <span className="status-dot" />
        Started
      </span>
    );
  }
  if (event.seats_left > 0) {
    return (
      <span className="badge badge-ok">
        <span className="status-dot" />
        {event.seats_left} of {event.capacity} left
      </span>
    );
  }
  return (
    <span className="badge badge-full">
      <span className="status-dot" />
      Full{event.waitlist_count > 0 ? ` · ${event.waitlist_count} waiting` : ""}
    </span>
  );
}

function CreateEventForm({ titleInputRef }: { titleInputRef: React.RefObject<HTMLInputElement | null> }) {
  const navigate = useNavigate();
  const [title, setTitle] = useState("");
  const [startsAt, setStartsAt] = useState("");
  const [capacity, setCapacity] = useState("10");
  const [error, setError] = useState<unknown>(null);
  const [submitting, setSubmitting] = useState(false);
  const fields = fieldErrors(error);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setSubmitting(true);
    setError(null);
    try {
      const event = await api.createEvent({
        title,
        starts_at: startsAt ? new Date(startsAt).toISOString() : "",
        capacity: Number(capacity),
      });
      navigate(`/events/${event.id}`);
    } catch (err) {
      setError(err);
      setSubmitting(false);
    }
  }

  return (
    <section className="card create-card" aria-labelledby="create-event-heading">
      <div className="card-header">
        <span className="card-icon">
          <PlusIcon size={18} />
        </span>
        <div>
          <h2 id="create-event-heading">Host an event</h2>
          <p className="muted small">Set a seat cap — waitlist activates automatically.</p>
        </div>
      </div>

      <form onSubmit={onSubmit} className="form">
        <label className="field">
          <span className="field-label">Event title</span>
          <input
            ref={titleInputRef}
            placeholder="e.g. Go Concurrency Workshop"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            maxLength={200}
            required
          />
          <FieldError message={fields.title} />
        </label>

        <label className="field">
          <span className="field-label">Date &amp; local time</span>
          <input
            type="datetime-local"
            value={startsAt}
            min={toLocalInputValue(new Date())}
            onChange={(e) => setStartsAt(e.target.value)}
            required
          />
          <FieldError message={fields.starts_at} />
        </label>

        <div className="field">
          <label htmlFor="event-capacity" className="field-label">
            Seat capacity
          </label>
          <input
            id="event-capacity"
            type="number"
            min={1}
            max={100000}
            step={1}
            value={capacity}
            onChange={(e) => setCapacity(e.target.value)}
            required
          />
          <div className="preset-row" role="group" aria-label="Quick capacity presets">
            {CAPACITY_PRESETS.map((n) => (
              <button
                key={n}
                type="button"
                className={`chip-btn ${Number(capacity) === n ? "is-active" : ""}`}
                onClick={() => setCapacity(String(n))}
              >
                {n} seats
              </button>
            ))}
          </div>
          <FieldError message={fields.capacity} />
        </div>

        {Object.keys(fields).length === 0 && <Alert error={error} />}

        <button type="submit" className="btn btn-primary btn-block" disabled={submitting}>
          {submitting ? "Creating event…" : "Publish event"}
        </button>
      </form>
    </section>
  );
}
