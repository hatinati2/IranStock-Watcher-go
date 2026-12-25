package httpapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName = "iranstock_go_session"
	sessionLifetime   = 12 * time.Hour
)

type webSession struct {
	Username      string
	CSRFToken     string
	Authenticated bool
	ExpiresAt     time.Time
	cookieID      string
}

type sessionStore struct {
	mu       sync.Mutex
	secret   []byte
	path     string
	sessions map[string]webSession
}

func newSessionStore(secret []byte, path string) *sessionStore {
	return &sessionStore{
		secret:   append([]byte(nil), secret...),
		path:     path,
		sessions: make(map[string]webSession),
	}
}

func (s *sessionStore) issue(w http.ResponseWriter, username string, authenticated bool) (*webSession, error) {
	idBytes := make([]byte, 32)
	csrfBytes := make([]byte, 32)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, err
	}
	if _, err := rand.Read(csrfBytes); err != nil {
		return nil, err
	}
	id := base64.RawURLEncoding.EncodeToString(idBytes)
	now := time.Now()
	value := webSession{
		Username:      username,
		CSRFToken:     base64.RawURLEncoding.EncodeToString(csrfBytes),
		Authenticated: authenticated,
		ExpiresAt:     now.Add(sessionLifetime),
		cookieID:      id,
	}
	s.mu.Lock()
	s.deleteExpiredLocked(now)
	s.sessions[id] = value
	s.mu.Unlock()
	http.SetCookie(w, s.cookie(value))
	return &value, nil
}

func (s *sessionStore) cookie(value webSession) *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookieName,
		Value:    s.signedID(value.cookieID),
		Path:     s.path,
		HttpOnly: true,
		Secure:   false, // The panel is intentionally HTTP-only.
		SameSite: http.SameSiteStrictMode,
		Expires:  value.ExpiresAt,
		MaxAge:   int(sessionLifetime.Seconds()),
	}
}

func (s *sessionStore) signedID(id string) string {
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(id))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return id + "." + signature
}

func (s *sessionStore) load(r *http.Request) (*webSession, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil, false
	}
	id, signature, ok := strings.Cut(cookie.Value, ".")
	if !ok || id == "" || signature == "" {
		return nil, false
	}
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(id))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(signature), []byte(expected)) != 1 {
		return nil, false
	}

	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	value, exists := s.sessions[id]
	if !exists {
		return nil, false
	}
	if !now.Before(value.ExpiresAt) {
		delete(s.sessions, id)
		return nil, false
	}
	copy := value
	return &copy, true
}

func (s *sessionStore) ensureAnonymous(w http.ResponseWriter, r *http.Request) (*webSession, error) {
	if value, ok := s.load(r); ok {
		return value, nil
	}
	return s.issue(w, "", false)
}

func (s *sessionStore) replace(w http.ResponseWriter, r *http.Request, username string) (*webSession, error) {
	if current, ok := s.load(r); ok {
		s.delete(current.cookieID)
	}
	return s.issue(w, username, true)
}

func (s *sessionStore) invalidate(w http.ResponseWriter, r *http.Request) {
	if current, ok := s.load(r); ok {
		s.delete(current.cookieID)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     s.path,
		HttpOnly: true,
		Secure:   false,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
}

func (s *sessionStore) delete(id string) {
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}

func (s *sessionStore) deleteExpiredLocked(now time.Time) {
	for id, value := range s.sessions {
		if !now.Before(value.ExpiresAt) {
			delete(s.sessions, id)
		}
	}
}
