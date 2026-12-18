import { useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api, CancellationPreview, CancelResult } from "../api/client";
import { Alert } from "../errors";
import { formatDateTime } from "../format";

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
      <section className="card narrow">
        <h1>Cancel registration</h1>
        {error ? (
          <>
            <Alert error={error} />
            <p className="muted">This cancellation link is invalid.</p>
          </>
        ) : (
          <p className="muted">Loading…</p>
        )}
        <Link to="/">← All events</Link>
      </section>
    );
  }

  const eventLink = <Link to={`/events/${preview.event_id}`}>Back to {preview.event_title}</Link>;

  if (result) {
    return (
      <section className="card narrow">
        <h1>Your spot has been cancelled</h1>
        <p>
          {result.previous_status === "confirmed"
            ? result.promoted
              ? "Your seat went to the first person on the waitlist."
              : "Your seat is now available for someone else."
            : "You have been removed from the waitlist."}
        </p>
        {eventLink}
      </section>
    );
  }

  return (
    <section className="card narrow">
      <h1>Cancel registration</h1>
      <dl className="details">
        <dt>Event</dt>
        <dd>{preview.event_title}</dd>
        <dt>When</dt>
        <dd>{formatDateTime(preview.starts_at)}</dd>
        <dt>Name</dt>
        <dd>{preview.name}</dd>
        <dt>Status</dt>
        <dd>
          {preview.status === "waitlisted"
            ? `Waitlisted (position #${preview.waitlist_position})`
            : preview.status === "confirmed"
              ? "Confirmed"
              : "Cancelled"}
        </dd>
      </dl>
      {preview.status === "cancelled" ? (
        <p className="notice">This registration is already cancelled.</p>
      ) : (
        <>
          <Alert error={error} />
          <button type="button" className="danger" onClick={confirm} disabled={submitting}>
            {submitting ? "Cancelling…" : "Confirm cancellation"}
          </button>
        </>
      )}
      <p>{eventLink}</p>
    </section>
  );
}
