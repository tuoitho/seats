import { useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api, CancellationPreview, CancelResult } from "../api/client";
import { Alert } from "../errors";
import { formatDateTime } from "../format";
import { ArrowLeftIcon, CheckCircleIcon, HourglassIcon, TicketIcon } from "../icons";

export function CancelPage() {
  const { token = "" } = useParams();
  const [preview, setPreview] = useState<CancellationPreview | null>(null);
  const [result, setResult] = useState<CancelResult | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    api.previewCancellation(token).then(setPreview).catch(setError);
  }, [token]);

  async function confirm() {
    setSubmitting(true);
    setError(null);
    try {
      setResult(await api.cancel(token));
    } catch (err) {
      setError(err);
    } finally {
      setSubmitting(false);
    }
  }

  if (!preview) {
    return (
      <div className="narrow-wrap">
        <Link to="/" className="back-link">
          <ArrowLeftIcon size={16} /> All events
        </Link>
        <section className="card cancel-stub">
          <h1>Cancel registration</h1>
          {error ? (
            <>
              <Alert error={error} />
              <p className="muted small">This cancellation link is invalid or does not exist.</p>
            </>
          ) : (
            <p className="muted">Looking up your registration…</p>
          )}
        </section>
      </div>
    );
  }

  const eventBackLink = (
    <Link to={`/events/${preview.event_id}`} className="btn btn-secondary btn-block">
      <ArrowLeftIcon size={16} /> Back to {preview.event_title}
    </Link>
  );

  if (result) {
    return (
      <div className="narrow-wrap">
        <section className="card cancel-stub">
          <div className="ticket-result-top">
            <div className="result-icon is-neutral">
              <CheckCircleIcon size={24} />
            </div>
            <div>
              <span className="eyebrow">REGISTRATION CANCELLED</span>
              <h1>Your spot has been released</h1>
            </div>
          </div>

          <p className="muted">
            {result.previous_status === "confirmed"
              ? result.promoted
                ? "Your confirmed seat was immediately transferred to the first person on the waitlist."
                : "Your seat is now open for another attendee."
              : "You have been removed from the waitlist queue."}
          </p>

          <div className="perforation" aria-hidden="true" />
          {eventBackLink}
        </section>
      </div>
    );
  }

  const statusLabel =
    preview.status === "waitlisted"
      ? `Waitlisted · Position #${preview.waitlist_position}`
      : preview.status === "confirmed"
        ? "Confirmed seat"
        : "Cancelled";

  return (
    <div className="narrow-wrap">
      <Link to={`/events/${preview.event_id}`} className="back-link">
        <ArrowLeftIcon size={16} /> Back to event
      </Link>

      <section className="card cancel-stub">
        <div className="card-header">
          <span className="card-icon">
            <TicketIcon size={18} />
          </span>
          <div>
            <span className="eyebrow">CANCELLATION PASS</span>
            <h1>Cancel registration</h1>
          </div>
        </div>

        <dl className="details-grid">
          <div>
            <dt>Event</dt>
            <dd className="dd-strong">{preview.event_title}</dd>
          </div>
          <div>
            <dt>Date &amp; time</dt>
            <dd>{formatDateTime(preview.starts_at)}</dd>
          </div>
          <div>
            <dt>Attendee</dt>
            <dd>{preview.name}</dd>
          </div>
          <div>
            <dt>Current status</dt>
            <dd>
              <span
                className={`badge ${
                  preview.status === "confirmed"
                    ? "badge-ok"
                    : preview.status === "waitlisted"
                      ? "badge-full"
                      : "badge-muted"
                }`}
              >
                <span className="status-dot" />
                {statusLabel}
              </span>
            </dd>
          </div>
        </dl>

        <div className="perforation" aria-hidden="true" />

        {preview.status === "cancelled" ? (
          <div className="stack">
            <div className="notice">
              <HourglassIcon size={16} />
              <span>This registration has already been cancelled. No further action is needed.</span>
            </div>
            {eventBackLink}
          </div>
        ) : (
          <div className="stack">
            <p className="muted small">
              {preview.status === "confirmed"
                ? "Confirming releases your seat immediately. If anyone is waiting, the first person in line is promoted automatically."
                : "Confirming removes you from the waitlist queue. You can always sign up again later at the back of the line."}
            </p>
            <Alert error={error} />
            <div className="btn-row">
              <button type="button" className="btn btn-danger" onClick={confirm} disabled={submitting}>
                {submitting ? "Cancelling…" : "Confirm cancellation"}
              </button>
              <Link to={`/events/${preview.event_id}`} className="btn btn-ghost">
                Keep my spot
              </Link>
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
