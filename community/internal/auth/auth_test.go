package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestHashAndCheckRoundtrip pins the bcrypt contract: hash never returns
// plaintext, the correct password checks, everything else is rejected.
func TestHashAndCheckRoundtrip(t *testing.T) {
	const pw = "s3cret-admin-pw"

	hash, err := HashPassword(pw)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if hash == "" || hash == pw {
		t.Fatalf("HashPassword returned %q, want a bcrypt hash", hash)
	}
	if !strings.HasPrefix(hash, "$2") {
		t.Errorf("hash %q does not look like bcrypt ($2…)", hash)
	}
	if !CheckPassword(hash, pw) {
		t.Error("correct password rejected")
	}
	if CheckPassword(hash, "wrong-pw") {
		t.Error("wrong password accepted")
	}
	if CheckPassword(hash, "") {
		t.Error("empty password accepted")
	}
	if CheckPassword("not-a-bcrypt-hash", pw) {
		t.Error("malformed hash accepted a password")
	}

	// Salting: two hashes of the same password must differ, both must check.
	hash2, err := HashPassword(pw)
	if err != nil {
		t.Fatalf("HashPassword (2nd): %v", err)
	}
	if hash == hash2 {
		t.Error("two hashes of the same password are identical (no salt)")
	}
	if !CheckPassword(hash2, pw) {
		t.Error("second hash rejects the correct password")
	}
}

// TestDummyPasswordHashValid pins the login timing equalizer: the dummy hash
// must be a real bcrypt hash of its seed password. A malformed hash would
// make bcrypt bail out instantly on the unknown-username login path, which
// is exactly the timing side channel this constant exists to close.
func TestDummyPasswordHashValid(t *testing.T) {
	if !CheckPassword(DummyPasswordHash, dummyPasswordSeed) {
		t.Fatal("DummyPasswordHash does not verify against its seed password")
	}
	if CheckPassword(DummyPasswordHash, "some-other-password") {
		t.Fatal("DummyPasswordHash accepted a password other than its seed")
	}
}

// TestSignAndVerifyRoundtrip pins the token contract: sign → verify returns
// the username; tampered payloads and different secrets are rejected.
func TestSignAndVerifyRoundtrip(t *testing.T) {
	t.Setenv("ADMIN_JWT_SECRET", "test-secret")

	tok, err := SignToken("admin")
	if err != nil {
		t.Fatalf("SignToken: %v", err)
	}
	if strings.Count(tok, ".") != 1 {
		t.Fatalf("token %q does not have the payload.sig shape", tok)
	}

	username, err := VerifyToken(tok)
	if err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if username != "admin" {
		t.Errorf("VerifyToken returned %q, want admin", username)
	}

	// Tampering with the payload must fail signature verification.
	if _, err := VerifyToken("x" + tok[1:]); !errors.Is(err, ErrSignature) {
		t.Errorf("tampered payload: err = %v, want ErrSignature", err)
	}

	// A token signed under a different secret must be rejected.
	t.Setenv("ADMIN_JWT_SECRET", "other-secret")
	if _, err := VerifyToken(tok); !errors.Is(err, ErrSignature) {
		t.Errorf("foreign secret: err = %v, want ErrSignature", err)
	}
}

// TestVerifyExpired pins the 24h expiry: a token issued more than one TTL ago
// is ErrExpired, and a fresh one is not.
func TestVerifyExpired(t *testing.T) {
	t.Setenv("ADMIN_JWT_SECRET", "test-secret")

	expired, err := signTokenAt("admin", time.Now().Add(-2*tokenTTL))
	if err != nil {
		t.Fatalf("signTokenAt: %v", err)
	}
	if _, err := VerifyToken(expired); !errors.Is(err, ErrExpired) {
		t.Errorf("expired token: err = %v, want ErrExpired", err)
	}

	fresh, err := signTokenAt("admin", time.Now().Add(-1*time.Minute))
	if err != nil {
		t.Fatalf("signTokenAt (fresh): %v", err)
	}
	if _, err := VerifyToken(fresh); err != nil {
		t.Errorf("fresh token rejected: %v", err)
	}
}

// TestVerifyMalformed pins rejection of every unparseable shape.
func TestVerifyMalformed(t *testing.T) {
	t.Setenv("ADMIN_JWT_SECRET", "test-secret")

	for _, bad := range []string{"", "onlyone", "a.b.c", ".", "!!.!!", "abc.", ".def"} {
		if _, err := VerifyToken(bad); err == nil {
			t.Errorf("VerifyToken(%q) accepted a malformed token", bad)
		}
	}
}

// TestNoSecret: without ADMIN_JWT_SECRET both signing and verifying refuse to
// run instead of silently using an empty key.
func TestNoSecret(t *testing.T) {
	t.Setenv("ADMIN_JWT_SECRET", "")

	if _, err := SignToken("admin"); !errors.Is(err, ErrNoSecret) {
		t.Errorf("SignToken without secret: err = %v, want ErrNoSecret", err)
	}
	if _, err := VerifyToken("whatever.whatever"); !errors.Is(err, ErrNoSecret) {
		t.Errorf("VerifyToken without secret: err = %v, want ErrNoSecret", err)
	}
}
