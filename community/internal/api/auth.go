// User auth API for nabard-community: email OTP login through the leme
// login-service (the game emails the code and returns it to us; we compare
// the user's input against it server-side), HMAC-signed session cookies, and
// profile lookup. Forum writes sit behind the same session (see forum.go).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"nabard-community/internal/auth"
	"nabard-community/internal/db"
	"nabard-community/internal/leme"
)

const (
	// sessionCookieName is the HttpOnly cookie carrying the user token.
	sessionCookieName = "session"
	// otpTTL is how long a requested code stays valid.
	otpTTL = 5 * time.Minute
	// maxOTPAttempts is the verify-attempt budget per code.
	maxOTPAttempts = 5
	// otpRequestsPerHourPerEmail caps OTP sends per email per hour.
	otpRequestsPerHourPerEmail = 5
)

// ctxUserEmailKey carries the verified session email through requireUser.
type ctxUserEmailKey struct{}

// userDTO is the public profile shape served by /api/me and otp/verify.
type userDTO struct {
	Email       string `json:"email"`
	GameUID     string `json:"gameUid"`
	Name        string `json:"name"`
	CastleLevel int    `json:"castleLevel"`
	Power       int64  `json:"power"`
	ServerID    int    `json:"serverId"`
}

// userToDTO maps a stored user row to its public JSON shape.
func userToDTO(u db.User) userDTO {
	return userDTO{
		Email:       u.Email,
		GameUID:     u.GameUID,
		Name:        u.GameName,
		CastleLevel: u.CastleLevel,
		Power:       u.Power,
		ServerID:    u.ServerID,
	}
}

// registerAuthRoutes mounts the user auth endpoints.
func (s *server) registerAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/otp/request", s.handleOTPRequest)
	mux.HandleFunc("POST /api/auth/otp/verify", s.handleOTPVerify)
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
}

// handleOTPRequest serves POST /api/auth/otp/request: {email}. It asks leme
// to email a code to the registered mailbox, stores the code's hash with a
// short TTL, and never discloses the code itself. Unknown emails and other
// leme failures are told apart so the frontend can message them in Persian.
func (s *server) handleOTPRequest(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !validEmail(email) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ایمیل نامعتبر است"})
		return
	}
	if !s.otpLimiter.allow(clientIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "درخواست بیش از حد؛ کمی بعد دوباره تلاش کنید"})
		return
	}
	recent, err := db.CountRecentOTPRequests(r.Context(), s.pool, email, time.Hour)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to check request history"})
		return
	}
	if recent >= otpRequestsPerHourPerEmail {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "درخواست بیش از حد؛ کمی بعد دوباره تلاش کنید"})
		return
	}

	code, err := s.leme.SendEmailCode(r.Context(), email)
	if errors.Is(err, leme.ErrEmailNotRegistered) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "این ایمیل در بازی ثبت نشده است"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "سرویس ارسال کد در دسترس نیست؛ دوباره تلاش کنید"})
		return
	}
	hash, err := auth.HashOTP(email, code)
	if err != nil {
		// Only reachable when ADMIN_JWT_SECRET is unset — a config error.
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server misconfigured"})
		return
	}
	if err := db.InsertOTPCode(r.Context(), s.pool, email, hash, otpTTL); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to store code"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ttl": int(otpTTL.Seconds())})
}

// handleOTPVerify serves POST /api/auth/otp/verify: {email, code}. On match
// it consumes the code, refreshes the profile from leme, upserts the user
// row, sets the session cookie, and returns the profile.
func (s *server) handleOTPVerify(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	var req struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	code := strings.TrimSpace(req.Code)
	if !validEmail(email) || !validOTPCode(code) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "کد یا ایمیل نامعتبر است"})
		return
	}

	otp, err := db.GetLatestOTPCode(r.Context(), s.pool, email)
	codeGone := "کد منقضی شده است؛ دوباره درخواست کنید"
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": codeGone})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load code"})
		return
	}
	if time.Now().After(otp.ExpiresAt) {
		_ = db.DeleteOTPCode(r.Context(), s.pool, otp.ID)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": codeGone})
		return
	}
	if otp.Attempts >= maxOTPAttempts {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "تلاش بیش از حد؛ کد جدید درخواست کنید"})
		return
	}
	if err := db.IncrementOTPAttempts(r.Context(), s.pool, otp.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update code"})
		return
	}
	hash, err := auth.HashOTP(email, code)
	if err != nil || hash != otp.CodeHash {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "کد اشتباه است"})
		return
	}
	if err := db.DeleteOTPCode(r.Context(), s.pool, otp.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to consume code"})
		return
	}

	// Refresh the game profile from leme. A leme outage must not block
	// login and must not blank the stored profile: when the fetch fails,
	// keep the stored values (or blanks on a first login), which the next
	// successful login will refresh.
	profile, profileErr := s.leme.GetProfile(r.Context(), email)
	if profileErr != nil {
		if stored, err := db.GetUserByEmail(r.Context(), s.pool, email); err == nil {
			profile = leme.Profile{
				UID:         stored.GameUID,
				Name:        stored.GameName,
				CastleLevel: stored.CastleLevel,
				Power:       stored.Power,
				ServerID:    stored.ServerID,
			}
		}
	}
	u, err := db.UpsertUser(r.Context(), s.pool, email, profile.UID, profile.Name,
		profile.CastleLevel, profile.Power, profile.ServerID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		return
	}

	token, err := auth.SignUserToken(email)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server misconfigured"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int((7 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, userToDTO(u))
}

// handleMe serves GET /api/me: the profile of the session's user, or 401.
func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	email, ok := sessionEmail(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	u, err := db.GetUserByEmail(r.Context(), s.pool, email)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load profile"})
		return
	}
	writeJSON(w, http.StatusOK, userToDTO(u))
}

// handleLogout serves POST /api/auth/logout: clears the session cookie.
func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// requireUser guards a handler: the request must carry a valid user session
// (cookie or Bearer header). The verified email rides along in the request
// context under ctxUserEmailKey.
func (s *server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		email, ok := sessionEmail(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "برای این بخش باید وارد شوید"})
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxUserEmailKey{}, email)))
	}
}

// sessionEmail returns the email of the verified user session carried by
// the request (session cookie first, then a Bearer token), or ok=false.
func sessionEmail(r *http.Request) (string, bool) {
	token := ""
	if c, err := r.Cookie(sessionCookieName); err == nil {
		token = c.Value
	} else if bearer, ok := bearerToken(r); ok {
		token = bearer
	}
	if token == "" {
		return "", false
	}
	email, err := auth.VerifyUserToken(token)
	if err != nil {
		return "", false
	}
	return email, true
}

// validEmail accepts a plain-looking email address: local@domain with no
// spaces and a sensible length. It is a first filter, not RFC 5322 — leme
// is the authority on which emails are registered.
func validEmail(email string) bool {
	if len(email) < 6 || len(email) > 254 || strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	return strings.Count(email, "@") == 1 && email[0] != '@' && !strings.HasSuffix(email, "@")
}

// validOTPCode accepts a 6-digit code, with or without leading zeros.
func validOTPCode(code string) bool {
	return regexp.MustCompile(`^\d{6}$`).MatchString(code)
}

// clientIP returns the caller's address, honoring X-Forwarded-For set by
// the traefik edge proxy (falls back to RemoteAddr).
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i >= 0 {
			xff = xff[:i]
		}
		return strings.TrimSpace(xff)
	}
	host := r.RemoteAddr
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return host
}

// ipLimiter is a coarse in-memory rate limiter for OTP sends: one request
// per minute and otpIPRequestsPerHour per hour per client IP. It is a
// second line of defense behind the per-email database limit and resets on
// restart — fine for a single-instance service.
type ipLimiter struct {
	mu          sync.Mutex
	last        map[string]time.Time
	count       map[string]int
	windowStart map[string]time.Time
}

// otpIPRequestsPerHour caps OTP sends per client IP per hour.
const otpIPRequestsPerHour = 10

// newIPLimiter returns an empty limiter.
func newIPLimiter() *ipLimiter {
	return &ipLimiter{
		last:        make(map[string]time.Time),
		count:       make(map[string]int),
		windowStart: make(map[string]time.Time),
	}
}

// allow reports whether the IP may send another OTP request right now and
// records the request when it may.
func (l *ipLimiter) allow(ip string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	// Opportunistic reset keeps the maps bounded on long-lived instances.
	if len(l.last) > 10000 {
		l.last = make(map[string]time.Time)
		l.count = make(map[string]int)
		l.windowStart = make(map[string]time.Time)
	}
	if last, ok := l.last[ip]; ok && now.Sub(last) < time.Minute {
		return false
	}
	if ws, ok := l.windowStart[ip]; ok && now.Sub(ws) < time.Hour {
		if l.count[ip] >= otpIPRequestsPerHour {
			return false
		}
	} else {
		l.windowStart[ip] = now
		l.count[ip] = 0
	}
	l.last[ip] = now
	l.count[ip]++
	return true
}
