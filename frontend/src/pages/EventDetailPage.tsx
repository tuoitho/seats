import { FormEvent, useCallback, useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api, EventDetail, Registration } from "../api/client";
import { Alert, FieldError, fieldErrors } from "../errors";
import { formatDateStub, formatDateTime, formatShortDate, hasStarted, initials } from "../format";
import {
  ArrowLeftIcon,
  CalendarIcon,
  CheckCircleIcon,
  CheckIcon,
  CopyIcon,
  ExternalLinkIcon,
  HourglassIcon,
  TicketIcon,
  UsersIcon,
} from "../icons";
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
      <div className="narrow-wrap">
        <Link to="/" className="back-link">
          <ArrowLeftIcon size={16} /> All events
        </Link>
        <div className="card">
          <Alert error={loadError} />
        </div>
      </div>
    );
  }

  if (!event) {
    return (
      <div className="skeleton-stack" aria-busy="true">
        <div className="skeleton-card tall" />
        <div className="skeleton-card" />
      </div>
    );
  }

  const started = hasStarted(event.starts_at);
  const stub = formatDateStub(event.starts_at);
  const ratio = Math.min(100, Math.round((event.confirmed_count / Math.max(event.capacity, 1)) * 100));

  return (
    <>
      <Link to="/" className="back-link">
        <ArrowLeftIcon size={16} /> All events
      </Link>

      <header className="detail-banner">
        <div className="detail-banner-main">
          <div className="date-stub date-stub-lg" aria-hidden="true">
            <span className="stub-month">{stub.month}</span>
            <span className="stub-day">{stub.day}</span>
            <span className="stub-weekday">{stub.weekday}</span>
          </div>

          <div className="detail-banner-copy">
            <div className="banner-badges">
              <SeatsBadge event={event} />
              <span className="mono-chip">
                {event.confirmed_count} / {event.capacity} seats filled
              </span>
            </div>
            <h1>{event.title}</h1>
            <p className="detail-when">
              <CalendarIcon size={16} />
              <span>{formatDateTime(event.starts_at)}</span>
            </p>
          </div>
        </div>

        <div className="seat-visualizer">
          <div className="seat-visualizer-head">
            <span className="small muted">Seat map</span>
            <span className="small mono muted">
              {event.seats_left > 0
                ? `${event.seats_left} open`
                : `Full · ${event.waitlist_count} in waitlist`}
            </span>
          </div>
          {event.capacity <= 24 ? (
            <div className="seat-dots" role="img" aria-label={`${event.confirmed_count} of ${event.capacity} seats taken`}>
              {Array.from({ length: event.capacity }, (_, i) => (
                <span
                  key={i}
                  className={`seat-dot ${i < event.confirmed_count ? "is-taken" : "is-open"}`}
                  title={i < event.confirmed_count ? "Taken" : "Available"}
                />
              ))}
              {event.waitlist_count > 0 && (
                <span className="seat-overflow mono">+{event.waitlist_count}</span>
              )}
            </div>
          ) : (
            <div className="meter-track meter-lg" aria-hidden="true">
              <div
                className={`meter-fill ${started ? "is-muted" : event.seats_left === 0 ? "is-full" : "is-open"}`}
                style={{ width: `${ratio}%` }}
              />
            </div>
          )}
        </div>
      </header>

      <div className="layout-two-col">
        <div className="roster-col">
          <section className="card">
            <div className="roster-head">
              <h2>
                <UsersIcon size={18} />
                Confirmed attendees
              </h2>
              <span className="mono-chip">
                {event.attendees.length} / {event.capacity}
              </span>
            </div>

            {event.attendees.length === 0 ? (
              <p className="muted empty-inline">No attendees yet — claim the first seat.</p>
            ) : (
              <ul className="roster-list">
                {event.attendees.map((a) => (
                  <li key={a.id} className="roster-item">
                    <span className="avatar avatar-confirmed" aria-hidden="true">
                      {initials(a.name)}
                    </span>
                    <span className="roster-name">{a.name}</span>
                    <span className="roster-date mono">{formatShortDate(a.joined_at)}</span>
                  </li>
                ))}
              </ul>
            )}
          </section>

          <section className="card">
            <div className="roster-head">
              <h2>
                <HourglassIcon size={18} />
                Waitlist queue
              </h2>
              <span className="mono-chip">{event.waitlist.length}</span>
            </div>

            {event.waitlist.length === 0 ? (
              <p className="muted empty-inline">
                {event.seats_left > 0
                  ? "Seats are still open — no waitlist needed."
                  : "Queue is empty. The next signup will be #1."}
              </p>
            ) : (
              <ol className="roster-list">
                {event.waitlist.map((w) => (
                  <li key={w.id} className="roster-item">
                    <span className="queue-pos mono">#{String(w.position).padStart(2, "0")}</span>
                    <span className="roster-name">{w.name}</span>
                    {w.position === 1 && <span className="next-tag">Next up</span>}
                    <span className="roster-date mono">{formatShortDate(w.joined_at)}</span>
                  </li>
                ))}
              </ol>
            )}
          </section>
        </div>

        <aside className="sticky-col">
          {registration ? (
            <RegistrationTicket registration={registration} onDone={() => setRegistration(null)} />
          ) : started ? (
            <section className="card">
              <h2>Signups closed</h2>
              <p className="muted">This event has already started, so new registrations are closed.</p>
            </section>
          ) : (
            <SignupForm
              eventId={event.id}
              full={event.seats_left === 0}
              waitlistCount={event.waitlist_count}
              onRegistered={(r) => {
                setRegistration(r);
                load();
              }}
            />
          )}
        </aside>
      </div>
    </>
  );
}

function SignupForm(props: {
  eventId: string;
  full: boolean;
  waitlistCount: number;
  onRegistered: (r: Registration) => void;
}) {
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
    <section className="card signup-card">
      <div className="card-header">
        <span className={`card-icon ${props.full ? "is-warn" : ""}`}>
          <TicketIcon size={18} />
        </span>
        <div>
          <h2>{props.full ? "Join the waitlist" : "Claim a seat"}</h2>
          <p className="muted small">
            {props.full
              ? `Next spot in queue is #${props.waitlistCount + 1}.`
              : "Instant confirmation — cancel anytime via link."}
          </p>
        </div>
      </div>

      {props.full && (
        <div className="notice">
          <HourglassIcon size={16} />
          <span>Event is full. If a confirmed attendee cancels, waitlist #1 is promoted automatically.</span>
        </div>
      )}

      <form onSubmit={onSubmit} className="form">
        <label className="field">
          <span className="field-label">Full name</span>
          <input
            placeholder="Ada Lovelace"
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={120}
            autoComplete="name"
            required
          />
          <FieldError message={fields.name} />
        </label>

        <label className="field">
          <span className="field-label">Email address</span>
          <input
            type="email"
            placeholder="ada@example.com"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            maxLength={254}
            autoComplete="email"
            required
          />
          <span className="field-hint">Used only for deduplication and your cancellation email. Never shown publicly.</span>
          <FieldError message={fields.email} />
        </label>

        {Object.keys(fields).length === 0 && <Alert error={error} />}

        <button
          type="submit"
          className={`btn btn-block ${props.full ? "btn-ink" : "btn-primary"}`}
          disabled={submitting}
        >
          {submitting ? "Submitting…" : props.full ? "Join waitlist" : "Confirm my seat"}
        </button>
      </form>
    </section>
  );
}

function RegistrationTicket({ registration, onDone }: { registration: Registration; onDone: () => void }) {
  const cancelUrl = window.location.origin + registration.cancel_path;
  const [copied, setCopied] = useState(false);
  const confirmed = registration.status === "confirmed";

  async function copy() {
    try {
      await navigator.clipboard.writeText(cancelUrl);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2200);
    } catch {
      setCopied(false);
    }
  }

  return (
    <section className={`ticket-result ${confirmed ? "is-confirmed" : "is-waitlisted"}`}>
      <div className="ticket-result-top">
        <div className="result-icon">
          {confirmed ? <CheckCircleIcon size={24} /> : <HourglassIcon size={24} />}
        </div>
        <div>
          <span className="eyebrow">
            {confirmed ? "SEAT CONFIRMED" : `WAITLIST POSITION #${registration.waitlist_position}`}
          </span>
          <h2>{confirmed ? `You're in, ${registration.name}` : `You're #${registration.waitlist_position} in line`}</h2>
        </div>
      </div>

      <p className="muted small">
        {confirmed
          ? `A confirmation email with your personal cancel link was sent to ${registration.email}.`
          : `If a confirmed attendee cancels, the first person on the waitlist moves up automatically and receives an email at ${registration.email}.`}
      </p>

      <div className="perforation" aria-hidden="true" />

      <div className="cancel-box">
        <div className="cancel-box-head">
          <strong>Personal cancellation link</strong>
          <span className="mono-chip">Private</span>
        </div>
        <p className="muted small">Keep this URL private — anyone who opens it can release your spot.</p>
        <code className="token-code">{cancelUrl}</code>
        <div className="btn-row">
          <button type="button" className="btn btn-ink" onClick={copy}>
            {copied ? <CheckIcon size={15} /> : <CopyIcon size={15} />}
            {copied ? "Copied" : "Copy link"}
          </button>
          <Link to={registration.cancel_path} className="btn btn-ghost">
            Open cancel page <ExternalLinkIcon size={14} />
          </Link>
        </div>
      </div>

      <button type="button" className="btn btn-secondary btn-block" onClick={onDone}>
        Sign up another attendee
      </button>
    </section>
  );
}
