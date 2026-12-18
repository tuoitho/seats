package service

import "testing"

func TestNormalizeEmail(t *testing.T) {
	cases := []struct {
		in    string
		want  string
		valid bool
	}{
		{"  Alice@Example.COM ", "alice@example.com", true},
		{"bob@example.co.uk", "bob@example.co.uk", true},
		{"", "", false},
		{"not-an-email", "", false},
		{"no-tld@localhost", "", false},
		{"Bob <bob@example.com>", "", false},
		{"a@b@example.com", "", false},
	}
	for _, c := range cases {
		var v validator
		got := normalizeEmail(&v, c.in)
		if valid := v.err() == nil; valid != c.valid {
			t.Errorf("normalizeEmail(%q) valid=%v, want %v", c.in, valid, c.valid)
		}
		if c.valid && got != c.want {
			t.Errorf("normalizeEmail(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
