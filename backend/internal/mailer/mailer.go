// Package mailer sends transactional emails over plain SMTP (e.g. Mailpit).
package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html/template"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

const smtpTimeout = 3 * time.Second

// RegistrationEmail describes a signup confirmation or waitlist notice.
type RegistrationEmail struct {
	To               string    `json:"to"`
	Name             string    `json:"name"`
	EventTitle       string    `json:"event_title"`
	StartsAt         time.Time `json:"starts_at"`
	EventURL         string    `json:"event_url"`
	CancelURL        string    `json:"cancel_url"`
	Status           string    `json:"status"`
	WaitlistPosition *int      `json:"waitlist_position,omitempty"`
}

// PromotionEmail notifies a waitlisted attendee that a seat opened for them.
type PromotionEmail struct {
	To         string    `json:"to"`
	Name       string    `json:"name"`
	EventTitle string    `json:"event_title"`
	StartsAt   time.Time `json:"starts_at"`
	EventURL   string    `json:"event_url"`
}

// CancellationEmail confirms that a registration has been cancelled.
type CancellationEmail struct {
	To             string    `json:"to"`
	Name           string    `json:"name"`
	EventTitle     string    `json:"event_title"`
	StartsAt       time.Time `json:"starts_at"`
	EventURL       string    `json:"event_url"`
	PreviousStatus string    `json:"previous_status"`
}

// SMTP sends emails to a local or relay SMTP server without TLS/auth (such as Mailpit).
type SMTP struct {
	addr     string
	fromAddr string
	fromHdr  string
}

// NewSMTP parses the From header and returns an SMTP mailer targeting addr (host:port).
func NewSMTP(addr, from string) (*SMTP, error) {
	if from == "" {
		from = "Seats <no-reply@seats.local>"
	}
	parsed, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("parse SMTP_FROM: %w", err)
	}
	return &SMTP{
		addr:     addr,
		fromAddr: parsed.Address,
		fromHdr:  parsed.String(),
	}, nil
}

func (m *SMTP) SendRegistration(ctx context.Context, msg RegistrationEmail) error {
	when := msg.StartsAt.UTC().Format("Mon, 02 Jan 2006 at 15:04 UTC")
	var subject, badge, heading, lead string
	if msg.Status == "confirmed" {
		subject = fmt.Sprintf("Confirmed: %s", msg.EventTitle)
		badge = "SEAT CONFIRMED"
		heading = fmt.Sprintf("You're in, %s!", msg.Name)
		lead = "Your seat is confirmed. Use the private link below if your plans change."
	} else {
		pos := 0
		if msg.WaitlistPosition != nil {
			pos = *msg.WaitlistPosition
		}
		subject = fmt.Sprintf("Waitlist #%d: %s", pos, msg.EventTitle)
		badge = fmt.Sprintf("WAITLIST #%d", pos)
		heading = fmt.Sprintf("You're #%d on the waitlist, %s", pos, msg.Name)
		lead = "The event is currently full. If a confirmed attendee cancels, the first person in line is promoted automatically and notified by email."
	}

	plain := fmt.Sprintf(
		"%s\n\nEvent: %s\nWhen: %s\n\n%s\n\nEvent page:\n%s\n\nPrivate cancellation link (do not share):\n%s\n",
		heading, msg.EventTitle, when, lead, msg.EventURL, msg.CancelURL,
	)
	htmlBody, err := renderHTML(emailTemplateData{
		Badge:      badge,
		BadgeColor: badgeColor(msg.Status),
		Heading:    heading,
		EventTitle: msg.EventTitle,
		When:       when,
		Lead:       lead,
		EventURL:   msg.EventURL,
		CancelURL:  msg.CancelURL,
	})
	if err != nil {
		return err
	}
	return m.send(ctx, msg.To, subject, plain, htmlBody)
}

func (m *SMTP) SendPromotion(ctx context.Context, msg PromotionEmail) error {
	when := msg.StartsAt.UTC().Format("Mon, 02 Jan 2006 at 15:04 UTC")
	subject := fmt.Sprintf("You're in! Seat opened for %s", msg.EventTitle)
	heading := fmt.Sprintf("Good news, %s — you're confirmed!", msg.Name)
	lead := "A spot opened up and you were automatically promoted from the waitlist. Your original cancellation link still works if you can no longer attend."

	plain := fmt.Sprintf(
		"%s\n\nEvent: %s\nWhen: %s\n\n%s\n\nEvent page:\n%s\n",
		heading, msg.EventTitle, when, lead, msg.EventURL,
	)
	htmlBody, err := renderHTML(emailTemplateData{
		Badge:      "PROMOTED FROM WAITLIST",
		BadgeColor: "#15693E",
		Heading:    heading,
		EventTitle: msg.EventTitle,
		When:       when,
		Lead:       lead,
		EventURL:   msg.EventURL,
	})
	if err != nil {
		return err
	}
	return m.send(ctx, msg.To, subject, plain, htmlBody)
}

func (m *SMTP) SendCancellation(ctx context.Context, msg CancellationEmail) error {
	when := msg.StartsAt.UTC().Format("Mon, 02 Jan 2006 at 15:04 UTC")
	subject := fmt.Sprintf("Cancelled: %s", msg.EventTitle)
	heading := fmt.Sprintf("Your registration was cancelled, %s", msg.Name)
	lead := "Your spot has been released. You can sign up again on the event page anytime if plans change."
	if msg.PreviousStatus == "waitlisted" {
		lead = "You have been removed from the waitlist queue. You can rejoin on the event page anytime."
	}

	plain := fmt.Sprintf(
		"%s\n\nEvent: %s\nWhen: %s\n\n%s\n\nEvent page:\n%s\n",
		heading, msg.EventTitle, when, lead, msg.EventURL,
	)
	htmlBody, err := renderHTML(emailTemplateData{
		Badge:      "CANCELLED",
		BadgeColor: "#57534E",
		Heading:    heading,
		EventTitle: msg.EventTitle,
		When:       when,
		Lead:       lead,
		EventURL:   msg.EventURL,
	})
	if err != nil {
		return err
	}
	return m.send(ctx, msg.To, subject, plain, htmlBody)
}

func (m *SMTP) send(ctx context.Context, to, subject, plainBody, htmlBody string) error {
	toAddr, err := mail.ParseAddress(strings.TrimSpace(to))
	if err != nil {
		return fmt.Errorf("invalid recipient: %w", err)
	}

	raw, err := buildMIME(m.fromHdr, toAddr.Address, sanitizeHeader(subject), plainBody, htmlBody)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", m.addr)
	if err != nil {
		return fmt.Errorf("dial smtp %s: %w", m.addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	host, _, err := net.SplitHostPort(m.addr)
	if err != nil {
		host = m.addr
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer func() { _ = client.Close() }()

	if err := client.Mail(m.fromAddr); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := client.Rcpt(toAddr.Address); err != nil {
		return fmt.Errorf("smtp RCPT TO: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	return client.Quit()
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.TrimSpace(s))
}

func badgeColor(status string) string {
	if status == "confirmed" {
		return "#15693E"
	}
	return "#9A4D00"
}

func buildMIME(from, to, subject, plainBody, htmlBody string) ([]byte, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	boundary := "seats-" + hex.EncodeToString(b)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", from)
	fmt.Fprintf(&buf, "To: %s\r\n", to)
	fmt.Fprintf(&buf, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&buf, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&buf, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	fmt.Fprintf(&buf, "Content-Type: text/plain; charset=utf-8\r\n\r\n")
	buf.WriteString(strings.ReplaceAll(plainBody, "\n", "\r\n"))
	buf.WriteString("\r\n")

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	fmt.Fprintf(&buf, "Content-Type: text/html; charset=utf-8\r\n\r\n")
	buf.WriteString(strings.ReplaceAll(htmlBody, "\n", "\r\n"))
	buf.WriteString("\r\n")

	fmt.Fprintf(&buf, "--%s--\r\n", boundary)
	return buf.Bytes(), nil
}

type emailTemplateData struct {
	Badge      string
	BadgeColor string
	Heading    string
	EventTitle string
	When       string
	Lead       string
	EventURL   string
	CancelURL  string
}

var emailTmpl = template.Must(template.New("email").Parse(`<!doctype html>
<html>
  <body style="margin:0;padding:24px;background:#f7f5f0;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#141413;">
    <table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:560px;margin:0 auto;background:#ffffff;border:1px solid #e5e0d8;border-radius:14px;overflow:hidden;">
      <tr>
        <td style="padding:20px 24px;border-bottom:1px dashed #cfc7ba;background:#f2efe8;">
          <strong style="font-size:16px;letter-spacing:-0.02em;color:#141413;">Seats</strong>
          <span style="float:right;font-family:monospace;font-size:11px;font-weight:700;letter-spacing:0.06em;color:{{.BadgeColor}};">{{.Badge}}</span>
        </td>
      </tr>
      <tr>
        <td style="padding:24px;">
          <h1 style="margin:0 0 12px;font-size:20px;line-height:1.25;color:#141413;">{{.Heading}}</h1>
          <p style="margin:0 0 18px;font-size:14px;line-height:1.55;color:#57534e;">{{.Lead}}</p>
          <div style="background:#f7f5f0;border:1px solid #e5e0d8;border-radius:10px;padding:14px 16px;margin-bottom:20px;">
            <div style="font-size:11px;font-family:monospace;text-transform:uppercase;letter-spacing:0.06em;color:#57534e;">Event</div>
            <div style="font-size:15px;font-weight:600;margin:2px 0 10px;color:#141413;">{{.EventTitle}}</div>
            <div style="font-size:11px;font-family:monospace;text-transform:uppercase;letter-spacing:0.06em;color:#57534e;">When</div>
            <div style="font-size:14px;margin-top:2px;color:#141413;">{{.When}}</div>
          </div>
          <p style="margin:0 0 16px;">
            <a href="{{.EventURL}}" style="display:inline-block;background:#141413;color:#ffffff;text-decoration:none;font-size:14px;font-weight:600;padding:10px 16px;border-radius:8px;">View event page</a>
          </p>
          {{if .CancelURL}}
          <div style="border-top:1px dashed #cfc7ba;padding-top:16px;margin-top:18px;">
            <div style="font-size:13px;font-weight:600;margin-bottom:4px;color:#141413;">Need to cancel?</div>
            <div style="font-size:12px;color:#57534e;margin-bottom:8px;">Keep this link private — anyone with it can release your spot.</div>
            <a href="{{.CancelURL}}" style="font-size:13px;color:#c23b1a;word-break:break-all;">{{.CancelURL}}</a>
          </div>
          {{end}}
        </td>
      </tr>
    </table>
  </body>
</html>`))

func renderHTML(data emailTemplateData) (string, error) {
	var buf bytes.Buffer
	if err := emailTmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("render email html: %w", err)
	}
	return buf.String(), nil
}
