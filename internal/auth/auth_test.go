package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPasswordHashAndVerify(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected short password to be rejected")
	}

	hash, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword("correct-horse-battery", hash) {
		t.Fatal("expected matching password to verify")
	}
	if VerifyPassword("wrong-password", hash) {
		t.Fatal("expected wrong password to fail")
	}
}

func TestTOTPVerificationAndReplayProtection(t *testing.T) {
	// RFC 6238 / RFC 4226 test secret: "12345678901234567890" (20 bytes) in base32
	secret := base32NoPad.EncodeToString([]byte("12345678901234567890"))
	ts := time.Unix(59, 0) // step 1

	code, err := TOTPCodeAt(secret, ts)
	if err != nil {
		t.Fatal(err)
	}
	if code != "287082" {
		t.Fatalf("expected RFC 6238 6-digit vector 287082 at t=59, got %s", code)
	}

	ok, step := VerifyTOTP(secret, code, ts, 0)
	if !ok || step != 1 {
		t.Fatalf("expected valid TOTP at step 1, got ok=%v step=%d", ok, step)
	}

	// Reusing the same code at the same step must fail (replay protection).
	if ok2, _ := VerifyTOTP(secret, code, ts, step); ok2 {
		t.Fatal("expected TOTP replay within same step to be rejected")
	}

	// Next window step succeeds.
	nextTs := time.Unix(90, 0) // step 3
	nextCode, _ := TOTPCodeAt(secret, nextTs)
	if ok3, step3 := VerifyTOTP(secret, nextCode, nextTs, step); !ok3 || step3 != 3 {
		t.Fatalf("expected next step TOTP to succeed, got ok=%v step=%d", ok3, step3)
	}
}

func TestLoginLimiter(t *testing.T) {
	lim := NewLoginLimiter(3, 5*time.Minute, 10*time.Minute)
	now := time.Now()
	if !lim.Allow("k", now) {
		t.Fatal("expected initial request to be allowed")
	}
	lim.RecordFailure("k", now)
	lim.RecordFailure("k", now.Add(time.Second))
	if !lim.Allow("k", now.Add(2*time.Second)) {
		t.Fatal("expected allow before threshold")
	}
	lim.RecordFailure("k", now.Add(3*time.Second))
	if lim.Allow("k", now.Add(4*time.Second)) {
		t.Fatal("expected lockout after 3 failures")
	}
	if !lim.Allow("k", now.Add(11*time.Minute)) {
		t.Fatal("expected unlock after lockout window")
	}
}

func TestQRCodeSVG(t *testing.T) {
	uri := ProvisioningURI("Vexel", "admin", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
	svg, err := QRCodeSVG(uri)
	if err != nil {
		t.Fatalf("QRCodeSVG failed: %v", err)
	}
	if !strings.HasPrefix(svg, `<svg xmlns="http://www.w3.org/2000/svg"`) || !strings.HasSuffix(svg, `</svg>`) {
		t.Fatalf("unexpected SVG output: %s", svg[:min(60, len(svg))])
	}
}
