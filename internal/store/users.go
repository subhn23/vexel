package store

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"vexel/internal/auth"
)

// ErrTOTPRequired indicates password succeeded for an admin account, but a TOTP code is missing or invalid.
var ErrTOTPRequired = errors.New("TOTP code required")

// ErrInvalidTOTP indicates a wrong, expired or already used code.
var ErrInvalidTOTP = errors.New("invalid or already used code; wait for the next one")

// EnrollError means the password was correct but the account has no confirmed
// authenticator yet. Secret must be confirmed with a code to finish sign-in.
type EnrollError struct{ Username, Secret string }

func (e *EnrollError) Error() string { return "authenticator enrollment required" }

// HasUsers reports whether at least one user account has been created.
func (s *Store) HasUsers() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.state.Users) > 0
}

// ListUsers returns all users sorted by username.
func (s *Store) ListUsers() []*User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*User, 0, len(s.state.Users))
	for _, u := range s.state.Users {
		out = append(out, cloneUser(u))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Username < out[j].Username
	})
	return out
}

// GetUser returns a snapshot of a user by ID.
func (s *Store) GetUser(id string) (*User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.state.Users[id]
	if !ok {
		return nil, false
	}
	return cloneUser(u), true
}

// GetUserSessionEpoch returns the current session epoch for invalidation checks.
func (s *Store) GetUserSessionEpoch(id string) (int64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sec, ok := s.secrets.UserSecrets[id]
	if !ok {
		return 0, false
	}
	return sec.SessionEpoch, true
}

// CreateUser creates a new user account. An admin created without a totpSecret enrolls at first sign-in.
// If onlyWhenEmpty is true, creation fails if any user already exists (atomic initial setup).
func (s *Store) CreateUser(username, password, role string, allowedTVs, allowedGroups []string, totpSecret string, onlyWhenEmpty bool) (*User, error) {
	uname := normalizeUsername(username)
	if uname == "" {
		return nil, errors.New("username must be 2-32 alphanumeric, '_', '-', or '.' characters")
	}
	if !isValidRole(role) {
		return nil, fmt.Errorf("invalid role %q", role)
	}
	pwHash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	uid, err := randomHex(8)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if onlyWhenEmpty && len(s.state.Users) > 0 {
		return nil, errors.New("initial admin setup already completed")
	}
	for _, existing := range s.state.Users {
		if strings.EqualFold(existing.Username, uname) {
			return nil, fmt.Errorf("username %q already exists", uname)
		}
	}

	u := &User{
		ID:            "usr-" + uid,
		Username:      uname,
		Role:          role,
		AllowedTVs:    dedupeTrimmed(allowedTVs),
		AllowedGroups: dedupeTrimmed(allowedGroups),
		TOTPEnabled:   role == RoleAdmin || strings.TrimSpace(totpSecret) != "",
		CreatedAt:     time.Now(),
	}
	sec := &userSecret{
		PasswordHash: pwHash,
		TOTPSecret:   strings.ToUpper(strings.TrimSpace(totpSecret)),
		SessionEpoch: 1,
	}

	s.state.Users[u.ID] = u
	s.secrets.UserSecrets[u.ID] = sec

	if err := s.saveSecretsLocked(); err != nil {
		delete(s.state.Users, u.ID)
		delete(s.secrets.UserSecrets, u.ID)
		return nil, err
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return cloneUser(u), nil
}

// UpdateUser updates role, permissions, password, or resets TOTP for an existing user.
// A reset account enrolls a new authenticator at its next sign-in.
func (s *Store) UpdateUser(id, role string, allowedTVs, allowedGroups []string, newPassword string, resetTOTP bool) (*User, error) {
	if role != "" && !isValidRole(role) {
		return nil, fmt.Errorf("invalid role %q", role)
	}
	var newHash string
	if newPassword != "" {
		var err error
		newHash, err = auth.HashPassword(newPassword)
		if err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	u, ok := s.state.Users[id]
	if !ok {
		return nil, fmt.Errorf("user %q not found", id)
	}
	sec := s.secrets.UserSecrets[id]
	if sec == nil {
		sec = &userSecret{SessionEpoch: 1}
		s.secrets.UserSecrets[id] = sec
	}

	nextRole := u.Role
	if role != "" {
		nextRole = role
	}
	if u.Role == RoleAdmin && nextRole != RoleAdmin && s.countAdminsLocked() <= 1 {
		return nil, errors.New("cannot demote the last admin user")
	}
	if nextRole == RoleAdmin && u.Role != RoleAdmin {
		u.TOTPEnabled = true
		if sec.TOTPSecret == "" {
			sec.SessionEpoch++
		}
	}
	u.Role = nextRole
	if allowedTVs != nil {
		u.AllowedTVs = dedupeTrimmed(allowedTVs)
	}
	if allowedGroups != nil {
		u.AllowedGroups = dedupeTrimmed(allowedGroups)
	}

	secDirty := true
	if newHash != "" {
		sec.PasswordHash = newHash
		sec.SessionEpoch++
		secDirty = true
	}
	if resetTOTP {
		sec.TOTPSecret = ""
		sec.PendingTOTPSecret = ""
		sec.LastTOTPStep = 0
		u.TOTPEnabled = true
		sec.SessionEpoch++
	}

	if secDirty {
		if err := s.saveSecretsLocked(); err != nil {
			return nil, err
		}
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return cloneUser(u), nil
}

// DeleteUser removes a non-last-admin user and its secrets.
func (s *Store) DeleteUser(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	u, ok := s.state.Users[id]
	if !ok {
		return fmt.Errorf("user %q not found", id)
	}
	if u.Role == RoleAdmin && s.countAdminsLocked() <= 1 {
		return errors.New("cannot delete the last admin user")
	}
	delete(s.state.Users, id)
	delete(s.secrets.UserSecrets, id)
	_ = s.saveSecretsLocked()
	return s.saveLocked()
}

// AuthenticateUser verifies username, password, and (when required) TOTP with replay protection.
func (s *Store) AuthenticateUser(username, password, totpCode string, now time.Time) (*User, error) {
	uname := strings.ToLower(strings.TrimSpace(username))
	if uname == "" || password == "" {
		return nil, errors.New("invalid username or password")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var target *User
	for _, u := range s.state.Users {
		if strings.ToLower(u.Username) == uname {
			target = u
			break
		}
	}
	if target == nil {
		return nil, errors.New("invalid username or password")
	}
	sec := s.secrets.UserSecrets[target.ID]
	if sec == nil || !auth.VerifyPassword(password, sec.PasswordHash) {
		return nil, errors.New("invalid username or password")
	}

	if target.Role != RoleAdmin && !target.TOTPEnabled {
		return cloneUser(target), nil
	}

	enrolling := sec.TOTPSecret == ""
	secret := sec.TOTPSecret
	if enrolling {
		if sec.PendingTOTPSecret == "" {
			pending, err := auth.GenerateTOTPSecret()
			if err != nil {
				return nil, err
			}
			sec.PendingTOTPSecret = pending
			if err := s.saveSecretsLocked(); err != nil {
				sec.PendingTOTPSecret = ""
				return nil, err
			}
		}
		secret = sec.PendingTOTPSecret
	}
	if strings.TrimSpace(totpCode) == "" {
		if enrolling {
			return nil, &EnrollError{Username: target.Username, Secret: secret}
		}
		return nil, ErrTOTPRequired
	}
	ok, step := auth.VerifyTOTP(secret, totpCode, now, sec.LastTOTPStep)
	if !ok {
		return nil, ErrInvalidTOTP
	}
	sec.LastTOTPStep = step
	if enrolling {
		sec.TOTPSecret, sec.PendingTOTPSecret = secret, ""
		target.TOTPEnabled = true
	}
	if err := s.saveSecretsLocked(); err != nil {
		return nil, err
	}
	if enrolling {
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return cloneUser(target), nil
}

// MarkTOTPStepUsed stops a code accepted during initial setup from being replayed.
func (s *Store) MarkTOTPStepUsed(id string, step int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sec := s.secrets.UserSecrets[id]
	if sec == nil {
		return fmt.Errorf("user %q not found", id)
	}
	sec.LastTOTPStep = step
	return s.saveSecretsLocked()
}

// CanUserAccessTV reports whether user u is permitted to view/use tv.
func CanUserAccessTV(u *User, tv *TV) bool {
	if u == nil || tv == nil {
		return false
	}
	if u.Role == RoleAdmin {
		return true
	}
	for _, id := range u.AllowedTVs {
		if id == tv.ID {
			return true
		}
	}
	if tv.Group != "" {
		for _, grp := range u.AllowedGroups {
			if strings.EqualFold(grp, tv.Group) {
				return true
			}
		}
	}
	return false
}

// FilterTVsForUser returns all TVs accessible to u.
func (s *Store) FilterTVsForUser(u *User) []*TV {
	all := s.ListTVs()
	if u != nil && u.Role == RoleAdmin {
		return all
	}
	out := make([]*TV, 0, len(all))
	for _, tv := range all {
		if CanUserAccessTV(u, tv) {
			out = append(out, tv)
		}
	}
	return out
}

func (s *Store) countAdminsLocked() int {
	n := 0
	for _, u := range s.state.Users {
		if u.Role == RoleAdmin {
			n++
		}
	}
	return n
}

func isValidRole(role string) bool {
	switch role {
	case RoleAdmin, RoleManager, RoleCast:
		return true
	default:
		return false
	}
}

func normalizeUsername(raw string) string {
	u := strings.ToLower(strings.TrimSpace(raw))
	if len(u) < 2 || len(u) > 32 {
		return ""
	}
	for _, r := range u {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
			return ""
		}
	}
	return u
}

func dedupeTrimmed(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func cloneUser(u *User) *User {
	cp := *u
	cp.AllowedTVs = append([]string(nil), u.AllowedTVs...)
	cp.AllowedGroups = append([]string(nil), u.AllowedGroups...)
	return &cp
}
