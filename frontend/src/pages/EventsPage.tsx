import { FormEvent, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api, EventSummary } from "../api/client";
import { Alert, FieldError, fieldErrors } from "../errors";
import { formatDateTime, hasStarted, toLocalInputValue } from "../format";

export function EventsPage() {
  const [events, setEvents] = useState<EventSummary[] | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);

  useEffect(() => {
    api.listEvents().then(setEvents).catch(setLoadError);
  }, []);

  return (
    <div className="layout-two-col">
      <section>
        <h1>Events</h1>
        <Alert error={loadError} />
        {events === null && !loadError && <p className="muted">Loading…</p>}
        {events?.length === 0 && <p className="muted">No events yet. Create the first one.</p>}
        <ul className="event-list">
          {events?.map((e) => (
            <li key={e.id}>
              <Link to={`/events/${e.id}`} className="event-card">
                <span className="event-card-title">{e.title}</span>
                <span className="muted">{formatDateTime(e.starts_at)}</span>
                <SeatsBadge event={e} />
              </Link>
            </li>
          ))}
        </ul>
      </section>
      <CreateEventForm />
    </div>
  );
}

export function SeatsBadge({ event }: { event: EventSummary }) {
  if (hasStarted(event.starts_at)) return <span className="badge badge-muted">Started</span>;
  if (event.seats_left > 0) {
    return (
      <span className="badge badge-ok">
        {event.seats_left} / {event.capacity} seats left
      </span>
    );
  }
  return (
    <span className="badge badge-full">
      Full{event.waitlist_count > 0 ? ` · ${event.waitlist_count} waitlisted` : ""}
    </span>
  );
}

function CreateEventForm() {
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
        // datetime-local is local time; send an absolute instant.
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
    <section className="card">
      <h2>Create an event</h2>
      <form onSubmit={onSubmit} className="form">
        <label>
          Title
          <input value={title} onChange={(e) => setTitle(e.target.value)} maxLength={200} required />
          <FieldError message={fields.title} />
        </label>
        <label>
          Date and time
          <input
            type="datetime-local"
            value={startsAt}
            min={toLocalInputValue(new Date())}
            onChange={(e) => setStartsAt(e.target.value)}
            required
          />
          <FieldError message={fields.starts_at} />
        </label>
        <label>
          Capacity
          <input
            type="number"
            min={1}
            max={100000}
            step={1}
            value={capacity}
            onChange={(e) => setCapacity(e.target.value)}
            required
          />
          <FieldError message={fields.capacity} />
        </label>
        {Object.keys(fields).length === 0 && <Alert error={error} />}
        <button type="submit" disabled={submitting}>
          {submitting ? "Creating…" : "Create event"}
        </button>
      </form>
    </section>
  );
}
