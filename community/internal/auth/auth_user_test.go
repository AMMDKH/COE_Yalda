package auth

import (
	"strings"
	"testing"
	"time"
)

// setTestSecret installs a fixed signing secret for one test.
func setTestSecret(t *testing.T) {
	t.Helper()
	t.Setenv("ADMIN_JWT_SECRET", "test-secret-for-user-tokens")
}

func TestSignUserTokenRoundTrip(t *testing.T) {
	setTestSecret(t)
	token, err := SignUserToken("ammdkh10@gmail.com")
	if err != nil {
		t.Fatalf("SignUserToken: %v", err)
	}
	email, err := VerifyUserToken(token)
	if err != nil {
		t.Fatalf("VerifyUserToken: %v", err)
	}
	if email != "ammdkh10@gmail.com" {
		t.Errorf("email = %q, want %q", email, "ammdkh10@gmail.com")
	}
}

func TestUserTokenFailsAdminVerify(t *testing.T) {
	setTestSecret(t)
	token, err := SignUserToken("ammdkh10@gmail.com")
	if err != nil {
		t.Fatalf("SignUserToken: %v", err)
	}
	if _, err := VerifyToken(token); err == nil {
		t.Error("user token passed admin VerifyToken; token spaces must be disjoint")
	}
}

func TestAdminTokenFailsUserVerify(t *testing.T) {
	setTestSecret(t)
	token, err := SignToken("someadmin")
	if err != nil {
		t.Fatalf("SignToken: %v", err)
	}
	if _, err := VerifyUserToken(token); err == nil {
		t.Error("admin token passed user VerifyUserToken; token spaces must be disjoint")
	}
}

func TestUserTokenExpiry(t *testing.T) {
	setTestSecret(t)
	// Forge a user token that expired two hours ago.
	token, err := signUserTokenAt("ammdkh10@gmail.com", time.Now().Add(-userTokenTTL-2*time.Hour))
	if err != nil {
		t.Fatalf("signUserTokenAt: %v", err)
	}
	if _, err := VerifyUserToken(token); err != ErrExpired {
		t.Errorf("err = %v, want ErrExpired", err)
	}
}

func TestUserTokenTampered(t *testing.T) {
	setTestSecret(t)
	token, err := SignUserToken("ammdkh10@gmail.com")
	if err != nil {
		t.Fatalf("SignUserToken: %v", err)
	}
	tampered := token + "x"
	if _, err := VerifyUserToken(tampered); err != ErrSignature {
		t.Errorf("err = %v, want ErrSignature", err)
	}
}

func TestSignUserTokenWithoutSecret(t *testing.T) {
	t.Setenv("ADMIN_JWT_SECRET", "")
	if _, err := SignUserToken("ammdkh10@gmail.com"); err != ErrNoSecret {
		t.Errorf("err = %v, want ErrNoSecret", err)
	}
}

func TestHashOTP(t *testing.T) {
	setTestSecret(t)
	h1, err := HashOTP("a@b.com", "123456")
	if err != nil {
		t.Fatalf("HashOTP: %v", err)
	}
	h2, err := HashOTP("a@b.com", "123456")
	if err != nil {
		t.Fatalf("HashOTP: %v", err)
	}
	if h1 != h2 {
		t.Error("HashOTP is not deterministic for the same input")
	}
	h3, _ := HashOTP("a@b.com", "654321")
	if h1 == h3 {
		t.Error("HashOTP collides across codes")
	}
	h4, _ := HashOTP("x@b.com", "123456")
	if h1 == h4 {
		t.Error("HashOTP collides across emails")
	}
	if strings.Contains(h1, "123456") {
		t.Error("HashOTP output leaks the code")
	}
}
