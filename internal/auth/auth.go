package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pbkdf2Iterations = 120_000
	pbkdf2SaltBytes  = 16
	pbkdf2KeyBytes   = 32
	totpPeriodSec    = 30
	totpDigits       = 6
)

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// HashPassword hashes a plaintext password using PBKDF2-HMAC-SHA256 with a random 16-byte salt.
func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", errors.New("password must be at least 8 characters")
	}
	salt := make([]byte, pbkdf2SaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2SHA256([]byte(password), salt, pbkdf2Iterations, pbkdf2KeyBytes)
	return fmt.Sprintf(
		"pbkdf2-sha256$%d$%s$%s",
		pbkdf2Iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

// VerifyPassword compares a plaintext password against a stored PBKDF2-HMAC-SHA256 hash.
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10_000 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(expected) == 0 {
		return false
	}
	actual := pbkdf2SHA256([]byte(password), salt, iters, len(expected))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// pbkdf2SHA256 implements RFC 8018 PBKDF2 with HMAC-SHA256 using only the Go standard library.
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := func(data []byte) []byte {
		m := hmac.New(sha256.New, password)
		_, _ = m.Write(data)
		return m.Sum(nil)
	}
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var dk []byte
	buf := make([]byte, len(salt)+4)
	copy(buf, salt)

	for block := 1; block <= numBlocks; block++ {
		binary.BigEndian.PutUint32(buf[len(salt):], uint32(block))
		u := prf(buf)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 2; i <= iter; i++ {
			u = prf(u)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

// GenerateTOTPSecret creates a random 160-bit base32-encoded TOTP secret.
func GenerateTOTPSecret() (string, error) {
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base32NoPad.EncodeToString(raw), nil
}

// ProvisioningURI builds a standard otpauth:// URI for authenticator apps.
func ProvisioningURI(issuer, username, secret string) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(username)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", strconv.Itoa(totpDigits))
	q.Set("period", strconv.Itoa(totpPeriodSec))
	// Authenticators show "+" literally, so spaces must be %20.
	return "otpauth://totp/" + label + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

// VerifyTOTP validates a 6-digit RFC 6238 TOTP code within +/- 1 time step,
// rejecting any step <= lastStep to prevent replay within the same window.
func VerifyTOTP(secret, code string, now time.Time, lastStep int64) (bool, int64) {
	cleanCode := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(cleanCode) != totpDigits {
		return false, 0
	}
	for _, r := range cleanCode {
		if r < '0' || r > '9' {
			return false, 0
		}
	}

	key, err := base32NoPad.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(key) == 0 {
		return false, 0
	}

	curStep := now.Unix() / totpPeriodSec
	for delta := int64(-1); delta <= 1; delta++ {
		step := curStep + delta
		if step < 0 || step <= lastStep {
			continue
		}
		expected := computeHOTP(key, uint64(step))
		if subtle.ConstantTimeCompare([]byte(cleanCode), []byte(expected)) == 1 {
			return true, step
		}
	}
	return false, 0
}

// TOTPCodeAt computes the 6-digit TOTP code at a specific timestamp (used in tests).
func TOTPCodeAt(secret string, at time.Time) (string, error) {
	key, err := base32NoPad.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", err
	}
	step := uint64(at.Unix() / totpPeriodSec)
	return computeHOTP(key, step), nil
}

func computeHOTP(key []byte, counter uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	m := hmac.New(sha1.New, key)
	_, _ = m.Write(msg[:])
	sum := m.Sum(nil)
	offset := sum[len(sum)-1] & 0x0F
	binCode := (uint32(sum[offset]&0x7F) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	mod := uint32(1_000_000)
	return fmt.Sprintf("%06d", binCode%mod)
}

// LoginLimiter rate-limits repeated failed authentication attempts.
type LoginLimiter struct {
	mu       sync.Mutex
	attempts map[string]*attemptRecord
	maxFails int
	window   time.Duration
	lockout  time.Duration
}

type attemptRecord struct {
	fails       int
	firstFailAt time.Time
	lockedUntil time.Time
}

// NewLoginLimiter constructs a brute-force login limiter.
func NewLoginLimiter(maxFails int, window, lockout time.Duration) *LoginLimiter {
	return &LoginLimiter{
		attempts: make(map[string]*attemptRecord),
		maxFails: maxFails,
		window:   window,
		lockout:  lockout,
	}
}

// Allow checks whether key is currently locked out.
func (l *LoginLimiter) Allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec, ok := l.attempts[key]
	if !ok {
		return true
	}
	if !rec.lockedUntil.IsZero() && now.Before(rec.lockedUntil) {
		return false
	}
	if !rec.lockedUntil.IsZero() && !now.Before(rec.lockedUntil) {
		delete(l.attempts, key)
	}
	return true
}

// RecordFailure records a failed login attempt for key.
func (l *LoginLimiter) RecordFailure(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.attempts) > 4096 {
		for k, r := range l.attempts {
			if now.Sub(r.firstFailAt) > l.window && (r.lockedUntil.IsZero() || now.After(r.lockedUntil)) {
				delete(l.attempts, k)
			}
		}
	}
	rec, ok := l.attempts[key]
	if !ok || now.Sub(rec.firstFailAt) > l.window {
		rec = &attemptRecord{firstFailAt: now}
		l.attempts[key] = rec
	}
	rec.fails++
	if rec.fails >= l.maxFails {
		rec.lockedUntil = now.Add(l.lockout)
	}
}

// Reset clears failure history after a successful login.
func (l *LoginLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}
