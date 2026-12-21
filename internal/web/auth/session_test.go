package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionSetAndRead(t *testing.T) {
	s := NewSessions("test-secret-key", time.Hour)
	rr := httptest.NewRecorder()
	s.Set(rr, "admin")

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range rr.Result().Cookies() {
		req.AddCookie(c)
	}
	if user := s.Username(req); user != "admin" {
		t.Fatalf("username=%q want admin", user)
	}
}

func TestSessionClear(t *testing.T) {
	s := NewSessions("test-secret-key", time.Hour)
	setRR := httptest.NewRecorder()
	s.Set(setRR, "admin")

	clearRR := httptest.NewRecorder()
	s.Clear(clearRR)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range clearRR.Result().Cookies() {
		req.AddCookie(c)
	}
	if user := s.Username(req); user != "" {
		t.Fatalf("expected empty user after clear, got %q", user)
	}
}

func TestSessionTamperRejected(t *testing.T) {
	s := NewSessions("test-secret-key", time.Hour)
	rr := httptest.NewRecorder()
	s.Set(rr, "admin")

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range rr.Result().Cookies() {
		c.Value = c.Value + "tampered"
		req.AddCookie(c)
	}
	if user := s.Username(req); user != "" {
		t.Fatal("tampered cookie should be rejected")
	}
}

func TestSessionWrongSecret(t *testing.T) {
	s1 := NewSessions("secret-a", time.Hour)
	s2 := NewSessions("secret-b", time.Hour)
	rr := httptest.NewRecorder()
	s1.Set(rr, "admin")

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range rr.Result().Cookies() {
		req.AddCookie(c)
	}
	if user := s2.Username(req); user != "" {
		t.Fatal("wrong secret should not validate cookie")
	}
}

func TestSessionNameWithColonAndExpiry(t *testing.T) {
	s := NewSessions("test-secret-key", time.Hour)
	req := func(s *Sessions) *http.Request {
		rr := httptest.NewRecorder()
		s.Set(rr, "ops:night")
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, c := range rr.Result().Cookies() {
			r.AddCookie(c)
		}
		return r
	}
	if user := s.Username(req(s)); user != "ops:night" {
		t.Errorf("username %q", user)
	}
	old := &Sessions{secret: s.secret, ttl: -time.Minute}
	if user := s.Username(req(old)); user != "" {
		t.Error("expired session accepted")
	}
}
