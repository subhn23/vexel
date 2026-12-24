package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"vexel/internal/auth"
)

func TestAdminEnrollsAtFirstSignInAndAfterReset(t *testing.T) {
	tmp := t.TempDir()
	st, err := New(filepath.Join(tmp, "data", "state.json"), filepath.Join(tmp, "media"), 8)
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser("boss", "password123", RoleAdmin, nil, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)

	enroll := func(at time.Time) string {
		t.Helper()
		var first, again *EnrollError
		if _, err := st.AuthenticateUser("boss", "password123", "", at); !errors.As(err, &first) {
			t.Fatalf("want enrollment, got %v", err)
		}
		if _, err := st.AuthenticateUser("boss", "password123", "000000x", at); !errors.Is(err, ErrInvalidTOTP) {
			t.Fatalf("want invalid code, got %v", err)
		}
		if _, err := st.AuthenticateUser("boss", "password123", "", at); !errors.As(err, &again) || again.Secret != first.Secret {
			t.Fatalf("pending secret must stay stable until confirmed: %v", err)
		}
		code, _ := auth.TOTPCodeAt(first.Secret, at)
		if _, err := st.AuthenticateUser("boss", "password123", code[:3]+" "+code[3:], at); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AuthenticateUser("boss", "password123", code, at); !errors.Is(err, ErrInvalidTOTP) {
			t.Fatalf("enrollment code replayed: %v", err)
		}
		return first.Secret
	}

	old := enroll(now)
	if _, err := st.UpdateUser(u.ID, "", nil, nil, "", true); err != nil {
		t.Fatal(err)
	}
	if next := enroll(now.Add(time.Minute)); next == old {
		t.Fatal("reset must issue a new secret")
	}
}
