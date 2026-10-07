// Package auth provides the admin authentication primitives for
// nabard-community: bcrypt password hashing and HMAC-signed bearer tokens.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// tokenTTL is how long a signed token stays valid.
const tokenTTL = 24 * time.Hour

// Errors returned by VerifyToken (and SignToken for ErrNoSecret). The API
// layer collapses every verification failure into a single 401 body, but the
// distinct sentinels keep tests and callers precise.
var (
	ErrNoSecret  = errors.New("ADMIN_JWT_SECRET is not set")
	ErrMalformed = errors.New("malformed token")
	ErrSignature = errors.New("bad token signature")
	ErrExpired   = errors.New("token expired")
)

// dummyPasswordSeed is the plaintext DummyPasswordHash was computed from.
// Only the hash is load-bearing; the seed exists so tests can prove the
// hash is a valid bcrypt hash (a malformed one would short-circuit the
// compare and re-open the timing side channel).
const dummyPasswordSeed = "nabard-timing-equalizer"

// DummyPasswordHash is a valid bcrypt hash (cost 10) of dummyPasswordSeed.
// The login handler compares the submitted password against it when the
// username does not exist, so the unknown-username path burns the same
// bcrypt work as the wrong-password path and the two failure modes cannot
// be told apart by response time.
const DummyPasswordHash = "$2a$10$lr3ATUD0I/uXPG6B1dBLpOQg9JslUy3lFFFTCOZRBTeyN9Oyxv.7u"

// HashPassword returns the bcrypt hash of pw.
func HashPassword(pw string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}

// CheckPassword reports whether pw matches the bcrypt hash. A malformed hash
// is a mismatch, never an error — login must answer 401 on bad data, not 500.
func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// claims is the signed payload of a token. Admin tokens carry Username and
// kind "admin" (or no kind — tokens signed before the kind field was added);
// user session tokens carry Email and kind "user". The kind keeps the two
// token spaces disjoint: an admin token never verifies as a user session and
// vice versa, even though both sign with the same secret.
type claims struct {
	Kind     string `json:"kind,omitempty"`
	Username string `json:"username,omitempty"`
	Email    string `json:"email,omitempty"`
	Exp      int64  `json:"exp"` // unix seconds
}

// SignToken returns an HMAC-SHA256-signed token for username, valid for 24
// hours. The token is base64url(payload) + "." + base64url(mac), where the
// mac signs the JSON claims with the ADMIN_JWT_SECRET env secret.
func SignToken(username string) (string, error) {
	return signClaimsAt(claims{Kind: "admin", Username: username}, time.Now(), tokenTTL)
}

// signTokenAt is SignToken with an explicit issue time; tests forge expired
// tokens through it.
func signTokenAt(username string, at time.Time) (string, error) {
	return signClaimsAt(claims{Kind: "admin", Username: username}, at, tokenTTL)
}

// userTokenTTL is how long a user session token stays valid: one week.
const userTokenTTL = 7 * 24 * time.Hour

// SignUserToken returns an HMAC-signed session token for the user with the
// given email, valid for userTokenTTL.
func SignUserToken(email string) (string, error) {
	return signClaimsAt(claims{Kind: "user", Email: email}, time.Now(), userTokenTTL)
}

// signUserTokenAt is SignUserToken with an explicit issue time; tests forge
// expired user tokens through it.
func signUserTokenAt(email string, at time.Time) (string, error) {
	return signClaimsAt(claims{Kind: "user", Email: email}, at, userTokenTTL)
}

// signClaimsAt marshals and signs c with an expiry of ttl from at.
func signClaimsAt(c claims, at time.Time, ttl time.Duration) (string, error) {
	secret := os.Getenv("ADMIN_JWT_SECRET")
	if secret == "" {
		return "", ErrNoSecret
	}
	c.Exp = at.Add(tokenTTL).Unix()
	payload, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encode claims: %w", err)
	}
	mac := sign(payload, []byte(secret))
	return base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(mac), nil
}

// VerifyToken checks the signature and expiry of token and returns the
// username it carries. ErrMalformed covers unparseable tokens, ErrSignature
// a bad mac (including tokens signed under a different secret), ErrExpired
// an expired token. User session tokens (kind "user") carry no username and
// therefore never verify here.
func VerifyToken(token string) (string, error) {
	c, err := verifyClaims(token)
	if err != nil {
		return "", err
	}
	if c.Username == "" {
		return "", ErrMalformed
	}
	return c.Username, nil
}

// VerifyUserToken checks the signature and expiry of a user session token
// and returns the email it carries. Admin tokens (kind "admin" or legacy
// tokens with a username) never verify here.
func VerifyUserToken(token string) (string, error) {
	c, err := verifyClaims(token)
	if err != nil {
		return "", err
	}
	if c.Kind != "user" || c.Email == "" {
		return "", ErrMalformed
	}
	return c.Email, nil
}

// verifyClaims splits token, checks the mac and expiry, and returns the
// claims. It is shared by VerifyToken and VerifyUserToken.
func verifyClaims(token string) (claims, error) {
	secret := os.Getenv("ADMIN_JWT_SECRET")
	if secret == "" {
		return claims{}, ErrNoSecret
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return claims{}, ErrMalformed
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return claims{}, ErrMalformed
	}
	mac, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims{}, ErrMalformed
	}
	if !hmac.Equal(mac, sign(payload, []byte(secret))) {
		return claims{}, ErrSignature
	}
	var c claims
	if err := json.Unmarshal(payload, &c); err != nil || c.Exp == 0 {
		return claims{}, ErrMalformed
	}
	if time.Now().Unix() > c.Exp {
		return claims{}, ErrExpired
	}
	return c, nil
}

// HashOTP returns the HMAC-SHA256 of the email+code pair keyed with the
// ADMIN_JWT_SECRET env secret, base64url-encoded. OTP codes are stored as
// this hash so a database leak does not reveal live codes.
func HashOTP(email, code string) (string, error) {
	secret := os.Getenv("ADMIN_JWT_SECRET")
	if secret == "" {
		return "", ErrNoSecret
	}
	mac := sign([]byte("otp:"+email+":"+code), []byte(secret))
	return base64.RawURLEncoding.EncodeToString(mac), nil
}

// sign returns the HMAC-SHA256 of payload keyed with secret.
func sign(payload, secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	return mac.Sum(nil)
}
