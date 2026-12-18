import { FormEvent, useCallback, useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api, EventDetail, Registration } from "../api/client";
import { Alert, FieldError, fieldErrors } from "../errors";
import { formatDateTime, hasStarted } from "../format";
import { SeatsBadge } from "./EventsPage";

export function EventDetailPage() {
  const { id = "" } = useParams();
  const [event, setEvent] = useState<EventDetail | null>(null);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [registration, setRegistration] = useState<Registration | null>(null);

  const load = useCallback(() => {
    api
      .getEvent(id)
      .then((e) => {
        setEvent(e);
        setLoadError(null);
      })
      .catch(setLoadError);
  }, [id]);

  useEffect(load, [load]);

  if (loadError && !event) {
    return (
      <>
        <Alert error={loadError} />
        <Link to="/">← All events</Link>
      </>
    );
  }
  if (!event) return <p className="muted">Loading…</p>;

  const started = hasStarted(event.starts_at);

  return (
    <>
      <Link to="/">← All events</Link>
      <header className="event-header">
        <h1>{event.title}</h1>
        <p className="muted">{formatDateTime(event.starts_at)}</p>
        <div className="stats">
          <SeatsBadge event={event} />
          <span className="muted">
            {event.confirmed_count} confirmed · capacity {event.capacity} · {event.waitlist_count} on waitlist
          </span>
        </div>
      </header>

      <div className="layout-two-col">
        <div>
          <section className="card">
            <h2>Attendees ({event.attendees.length})</h2>
            {event.attendees.length === 0 ? (
              <p className="muted">No one yet.</p>
            ) : (
              <ul className="people">
                {event.attendees.map((a) => (
                  <li key={a.id}>{a.name}</li>
                ))}
              </ul>
            )}
          </section>
          <section className="card">
            <h2>Waitlist ({event.waitlist.length})</h2>
            {event.waitlist.length === 0 ? (
              <p className="muted">Nobody is waiting.</p>
            ) : (
              <ol className="people">
                {event.waitlist.map((w) => (
                  <li key={w.id}>
                    <span className="position">#{w.position}</span> {w.name}
                  </li>
                ))}
              </ol>
            )}
          </section>
        </div>

        <div>
          {registration ? (
            <RegistrationResult registration={registration} onDone={() => setRegistration(null)} />
          ) : started ? (
            <section className="card">
              <h2>Sign up</h2>
              <p className="muted">This event has started, so signups are closed.</p>
            </section>
          ) : (
            <SignupForm
              eventId={event.id}
              full={event.seats_left === 0}
              onRegistered={(r) => {
                setRegistration(r);
                load();
              }}
            />
          )}
        </div>
      </div>
    </>
  );
}

function SignupForm(props: { eventId: string; full: boolean; onRegistered: (r: Registration) => void }) {
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [submitting, setSubmitting] = useState(false);
  const fields = fieldErrors(error);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setSubmitting(true);
    setError(null);
    try {
      props.onRegistered(await api.register(props.eventId, { name, email }));
    } catch (err) {
      setError(err);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <section className="card">
      <h2>Sign up</h2>
      {props.full && <p className="notice">This event is full. Signing up puts you on the waitlist.</p>}
      <form onSubmit={onSubmit} className="form">
        <label>
          Name
          <input value={name} onChange={(e) => setName(e.target.value)} maxLength={120} autoComplete="name" required />
          <FieldError message={fields.name} />
        </label>
        <label>
          Email
          <input
            type="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            maxLength={254}
            autoComplete="email"
            required
          />
          <FieldError message={fields.email} />
        </label>
        {Object.keys(fields).length === 0 && <Alert error={error} />}
        <button type="submit" disabled={submitting}>
          {submitting ? "Signing up…" : props.full ? "Join waitlist" : "Sign up"}
        </button>
      </form>
    </section>
  );
}

function RegistrationResult({ registration, onDone }: { registration: Registration; onDone: () => void }) {
  const cancelUrl = window.location.origin + registration.cancel_path;
  const [copied, setCopied] = useState(false);

  async function copy() {
    try {
      await navigator.clipboard.writeText(cancelUrl);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  return (
    <section className="card result">
      {registration.status === "confirmed" ? (
        <h2 className="ok">You're confirmed, {registration.name}!</h2>
      ) : (
        <h2 className="warn">You're on the waitlist — position #{registration.waitlist_position}</h2>
      )}
      {registration.status === "waitlisted" && (
        <p>If a confirmed attendee cancels, the first person on the waitlist is promoted automatically.</p>
      )}
      <div className="cancel-link">
        <p>
          <strong>Your cancellation link</strong>
          <br />
          <span className="muted">
            Keep it private: anyone with this link can cancel your spot. In a real deployment it would be emailed to{" "}
            {registration.email}; here it is shown once instead.
          </span>
        </p>
        <code>{cancelUrl}</code>
        <div className="row">
          <button type="button" onClick={copy}>
            {copied ? "Copied" : "Copy link"}
          </button>
          <Link to={registration.cancel_path}>Open cancel page</Link>
        </div>
      </div>
      <button type="button" className="secondary" onClick={onDone}>
        Sign up someone else
      </button>
    </section>
  );
}
