package service

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrNotFound          = errors.New("not found")
	ErrAlreadyRegistered = errors.New("email already has an active registration for this event")
	ErrAlreadyCancelled  = errors.New("registration is already cancelled")
	ErrEventStarted      = errors.New("event has already started; signups are closed")
)

// ValidationError lists per-field problems with client input.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for field, msg := range e.Fields {
		parts = append(parts, fmt.Sprintf("%s: %s", field, msg))
	}
	return "invalid input: " + strings.Join(parts, "; ")
}

type validator struct{ fields map[string]string }

func (v *validator) add(field, msg string) {
	if v.fields == nil {
		v.fields = map[string]string{}
	}
	if _, exists := v.fields[field]; !exists {
		v.fields[field] = msg
	}
}

func (v *validator) err() error {
	if len(v.fields) == 0 {
		return nil
	}
	return &ValidationError{Fields: v.fields}
}

const (
	maxTitleLen = 200
	maxNameLen  = 120
	maxEmailLen = 254
	maxCapacity = 100000
	minCapacity = 1
)

func validateText(v *validator, field, value string, maxLen int) string {
	value = strings.TrimSpace(value)
	switch n := utf8.RuneCountInString(value); {
	case n == 0:
		v.add(field, "This field is required.")
	case n > maxLen:
		v.add(field, fmt.Sprintf("Must be at most %d characters.", maxLen))
	}
	return value
}

// normalizeEmail trims and lower-cases the address so that duplicates are
// detected case-insensitively by the partial unique index.
func normalizeEmail(v *validator, raw string) string {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" {
		v.add("email", "This field is required.")
		return email
	}
	if len(email) > maxEmailLen {
		v.add("email", fmt.Sprintf("Must be at most %d characters.", maxEmailLen))
		return email
	}
	// Reject display-name forms such as "Bob <bob@example.com>".
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !strings.Contains(email[strings.LastIndex(email, "@")+1:], ".") {
		v.add("email", "Must be a valid email address.")
	}
	return email
}

func validateStartsAt(v *validator, startsAt time.Time, now time.Time) {
	if startsAt.IsZero() {
		v.add("starts_at", "This field is required.")
		return
	}
	if !startsAt.After(now) {
		v.add("starts_at", "Must be in the future.")
	}
}

func validateCapacity(v *validator, capacity int) {
	if capacity < minCapacity || capacity > maxCapacity {
		v.add("capacity", fmt.Sprintf("Must be between %d and %d.", minCapacity, maxCapacity))
	}
}
