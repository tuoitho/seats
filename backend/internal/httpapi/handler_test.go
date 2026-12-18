package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"seats/internal/httpapi"
	"seats/internal/service"
	"seats/internal/testdb"
)

// HTTP tests guard the public contract: what data leaves the server, how bad
// input is rejected, and that GET requests never change state.

func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	pool := testdb.New(t, "test_httpapi")
	h := httpapi.NewHandler(service.New(pool), pool, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func decode[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(bytes.NewBufferString(body)).Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return v
}

func futureRFC3339() string {
	return time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
}

func createEvent(t *testing.T, srv *httptest.Server, capacity int) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"title": "Meetup", "starts_at": futureRFC3339(), "capacity": capacity})
	status, resp := do(t, srv, http.MethodPost, "/api/events", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create event: %d %s", status, resp)
	}
	return decode[struct {
		ID string `json:"id"`
	}](t, resp).ID
}

type signup struct {
	Status           string `json:"status"`
	WaitlistPosition *int   `json:"waitlist_position"`
	CancelToken      string `json:"cancel_token"`
	CancelPath       string `json:"cancel_path"`
}

func signUp(t *testing.T, srv *httptest.Server, eventID, name, email string) signup {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name, "email": email})
	status, resp := do(t, srv, http.MethodPost, "/api/events/"+eventID+"/registrations", string(body))
	if status != http.StatusCreated {
		t.Fatalf("sign up: %d %s", status, resp)
	}
	return decode[signup](t, resp)
}

func TestEventPage_DoesNotExposeEmailsOrTokens(t *testing.T) {
	srv := newServer(t)
	ev := createEvent(t, srv, 1)
	confirmed := signUp(t, srv, ev, "Ada", "ada.secret@example.com")
	waitlisted := signUp(t, srv, ev, "Alan", "alan.secret@example.com")
	if waitlisted.Status != "waitlisted" || *waitlisted.WaitlistPosition != 1 {
		t.Fatalf("second signup = %+v, want waitlisted #1", waitlisted)
	}
	if confirmed.CancelPath != "/cancel/"+confirmed.CancelToken {
		t.Fatalf("cancel_path = %q", confirmed.CancelPath)
	}

	for _, path := range []string{"/api/events/" + ev, "/api/events"} {
		status, body := do(t, srv, http.MethodGet, path, "")
		if status != http.StatusOK {
			t.Fatalf("GET %s: %d", path, status)
		}
		for _, secret := range []string{"secret@example.com", "email", confirmed.CancelToken, waitlisted.CancelToken, "token"} {
			if strings.Contains(body, secret) {
				t.Errorf("GET %s leaks %q: %s", path, secret, body)
			}
		}
	}
	_, body := do(t, srv, http.MethodGet, "/api/events/"+ev, "")
	if !strings.Contains(body, `"name":"Ada"`) || !strings.Contains(body, `"name":"Alan"`) {
		t.Fatalf("event page missing attendee names: %s", body)
	}
}

func TestInvalidPayloads_Return400(t *testing.T) {
	srv := newServer(t)
	ev := createEvent(t, srv, 2)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	future := futureRFC3339()

	cases := []struct {
		name, path, body, field string
	}{
		{"malformed json", "/api/events", `{"title":`, ""},
		{"unknown field", "/api/events", `{"title":"x","starts_at":"` + future + `","capacity":1,"admin":true}`, ""},
		{"blank title", "/api/events", `{"title":"   ","starts_at":"` + future + `","capacity":1}`, "title"},
		{"zero capacity", "/api/events", `{"title":"x","starts_at":"` + future + `","capacity":0}`, "capacity"},
		{"negative capacity", "/api/events", `{"title":"x","starts_at":"` + future + `","capacity":-3}`, "capacity"},
		{"capacity as string", "/api/events", `{"title":"x","starts_at":"` + future + `","capacity":"5"}`, ""},
		{"past date", "/api/events", `{"title":"x","starts_at":"` + past + `","capacity":1}`, "starts_at"},
		{"non RFC3339 date", "/api/events", `{"title":"x","starts_at":"tomorrow","capacity":1}`, "starts_at"},
		{"missing name", "/api/events/" + ev + "/registrations", `{"name":"","email":"a@example.com"}`, "name"},
		{"bad email", "/api/events/" + ev + "/registrations", `{"name":"A","email":"nope"}`, "email"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, body := do(t, srv, http.MethodPost, c.path, c.body)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", status, body)
			}
			if c.field != "" && !strings.Contains(body, `"`+c.field+`"`) {
				t.Fatalf("error does not mention field %q: %s", c.field, body)
			}
		})
	}

	if _, body := do(t, srv, http.MethodGet, "/api/events/"+ev, ""); strings.Contains(body, `"confirmed_count":1`) {
		t.Fatalf("invalid signup changed state: %s", body)
	}
}

func TestCancelFlow_PreviewIsReadOnlyAndCancelIsIdempotentSafe(t *testing.T) {
	srv := newServer(t)
	ev := createEvent(t, srv, 1)
	a := signUp(t, srv, ev, "Ada", "ada@example.com")
	signUp(t, srv, ev, "Alan", "alan@example.com")

	for range 3 {
		status, body := do(t, srv, http.MethodGet, "/api/cancellations/"+a.CancelToken, "")
		if status != http.StatusOK || !strings.Contains(body, `"status":"confirmed"`) {
			t.Fatalf("preview: %d %s", status, body)
		}
	}
	_, before := do(t, srv, http.MethodGet, "/api/events/"+ev, "")
	if !strings.Contains(before, `"confirmed_count":1,"waitlist_count":1`) {
		t.Fatalf("GET preview mutated state: %s", before)
	}

	status, body := do(t, srv, http.MethodPost, "/api/cancellations/"+a.CancelToken, "")
	if status != http.StatusOK || !strings.Contains(body, `"promoted":true`) {
		t.Fatalf("cancel: %d %s", status, body)
	}
	if strings.Contains(body, "Alan") || strings.Contains(body, "alan@") {
		t.Fatalf("cancel response leaks the promoted attendee: %s", body)
	}
	if status, _ := do(t, srv, http.MethodPost, "/api/cancellations/"+a.CancelToken, ""); status != http.StatusConflict {
		t.Fatalf("second cancel status = %d, want 409", status)
	}
}

func TestErrors_NotFoundAndConflict(t *testing.T) {
	srv := newServer(t)
	ev := createEvent(t, srv, 5)
	signUp(t, srv, ev, "Ada", "ada@example.com")

	notFound := []struct{ method, path string }{
		{http.MethodGet, "/api/events/not-a-uuid"},
		{http.MethodGet, "/api/events/7d0f5f4e-3c1b-4e0e-9d55-2f1d1c3e4b5a"},
		{http.MethodGet, "/api/cancellations/bogus-token"},
		{http.MethodPost, "/api/cancellations/bogus-token"},
		{http.MethodGet, "/api/nope"},
	}
	for _, c := range notFound {
		if status, body := do(t, srv, c.method, c.path, ""); status != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404: %s", c.method, c.path, status, body)
		}
	}

	status, body := do(t, srv, http.MethodPost, "/api/events/"+ev+"/registrations", `{"name":"Ada 2","email":"ADA@example.com"}`)
	if status != http.StatusConflict || !strings.Contains(body, "already_registered") {
		t.Fatalf("duplicate signup = %d %s, want 409 already_registered", status, body)
	}
}
