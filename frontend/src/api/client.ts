export type EventSummary = {
  id: string;
  title: string;
  starts_at: string;
  capacity: number;
  confirmed_count: number;
  waitlist_count: number;
  seats_left: number;
  created_at: string;
};

export type Attendee = { id: number; name: string; joined_at: string };
export type WaitlistEntry = Attendee & { position: number };

export type EventDetail = EventSummary & {
  attendees: Attendee[];
  waitlist: WaitlistEntry[];
};

export type RegistrationStatus = "confirmed" | "waitlisted" | "cancelled";

export type Registration = {
  id: number;
  event_id: string;
  name: string;
  email: string;
  status: RegistrationStatus;
  waitlist_position: number | null;
  cancel_token: string;
  cancel_path: string;
};

export type CancellationPreview = {
  event_id: string;
  event_title: string;
  starts_at: string;
  name: string;
  status: RegistrationStatus;
  waitlist_position: number | null;
};

export type CancelResult = {
  event_id: string;
  previous_status: RegistrationStatus;
  status: "cancelled";
  promoted: boolean;
};

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly fields: Record<string, string> = {},
  ) {
    super(message);
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: { "Content-Type": "application/json", ...init?.headers },
  });
  const body = await res.json().catch(() => null);
  if (!res.ok) {
    const err = body?.error;
    throw new ApiError(res.status, err?.code ?? "unknown", err?.message ?? `Request failed (${res.status})`, err?.fields);
  }
  return body as T;
}

export const api = {
  listEvents: () => request<{ events: EventSummary[] }>("/api/events").then((r) => r.events),

  createEvent: (input: { title: string; starts_at: string; capacity: number }) =>
    request<EventSummary>("/api/events", { method: "POST", body: JSON.stringify(input) }),

  getEvent: (id: string) => request<EventDetail>(`/api/events/${encodeURIComponent(id)}`),

  register: (eventId: string, input: { name: string; email: string }) =>
    request<Registration>(`/api/events/${encodeURIComponent(eventId)}/registrations`, {
      method: "POST",
      body: JSON.stringify(input),
    }),

  previewCancellation: (token: string) =>
    request<CancellationPreview>(`/api/cancellations/${encodeURIComponent(token)}`),

  cancel: (token: string) =>
    request<CancelResult>(`/api/cancellations/${encodeURIComponent(token)}`, { method: "POST" }),
};
