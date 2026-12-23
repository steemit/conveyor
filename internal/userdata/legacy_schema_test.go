package userdata

import (
	"testing"
	"time"

	"github.com/steemit/conveyor/internal/jsonrpc"
	"github.com/steemit/conveyor/internal/models"
	"github.com/steemit/conveyor/internal/modelstest"
)

func legacyUserData(t *testing.T) *UserData {
	db, _ := modelstest.LegacyPostgres(t)
	return New(db, "admin")
}

// TestLegacyPostgres_UserDataAgainstLegacySchema runs the user-data handlers
// against a database created by the TypeScript version (#67): legacy records
// are visible again, in particular to the email/phone registration checks.
func TestLegacyPostgres_UserDataAgainstLegacySchema(t *testing.T) {
	u := legacyUserData(t)
	admin := adminCtx()

	// A record written by the TypeScript version is readable.
	result, err := u.getUserData(userCtx("legacy-alice"), &jsonrpc.Request{Params: []byte(`{"account":"legacy-alice"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if m := result.(map[string]any); m["email"] != "legacy-alice@example.com" || m["phone"] != "+15550000001" {
		t.Fatalf("expected the legacy record, got %v", m)
	}

	// ...and counts as registered.
	checks := []struct {
		name    string
		handler func(*jsonrpc.Context, *jsonrpc.Request) (any, error)
		params  string
		want    bool
	}{
		{"legacy email", u.isEmailRegistered, `{"email":"legacy-alice@example.com"}`, true},
		{"legacy email without phone", u.isEmailRegistered, `{"email":"legacy-bob@example.com"}`, true},
		{"legacy phone", u.isPhoneRegistered, `{"phone":"+15550000001"}`, true},
		{"unknown email", u.isEmailRegistered, `{"email":"nobody@example.com"}`, false},
	}
	for _, c := range checks {
		result, err := c.handler(admin, &jsonrpc.Request{Params: []byte(c.params)})
		if err != nil {
			t.Fatal(err)
		}
		if got := result.(bool); got != c.want {
			t.Errorf("%s: registered = %v, want %v", c.name, got, c.want)
		}
	}

	// set_user_data on a new account fills the legacy NOT NULL timestamps.
	if _, err := u.setUserData(userCtx("carol"), &jsonrpc.Request{Params: []byte(`{"account":"carol","userData":{"email":"carol@example.com"}}`)}); err != nil {
		t.Fatal(err)
	}
	var carol models.User
	if err := u.db.First(&carol, "account = ?", "carol").Error; err != nil {
		t.Fatal(err)
	}
	if carol.CreatedAt.IsZero() || carol.UpdatedAt.IsZero() {
		t.Fatalf("expected createdAt/updatedAt to be set: %+v", carol)
	}

	// The update path bumps updatedAt.
	created := carol.UpdatedAt
	time.Sleep(5 * time.Millisecond)
	if _, err := u.setUserData(userCtx("carol"), &jsonrpc.Request{Params: []byte(`{"account":"carol","userData":{"phone":"+15550000002"}}`)}); err != nil {
		t.Fatal(err)
	}
	if err := u.db.First(&carol, "account = ?", "carol").Error; err != nil {
		t.Fatal(err)
	}
	if !carol.UpdatedAt.After(created) || carol.Phone == nil {
		t.Fatalf("expected updatedAt bumped and phone stored: %+v", carol)
	}

	// The legacy unique constraint on users.email surfaces as the 400
	// clients already know.
	_, err = u.setUserData(userCtx("dave"), &jsonrpc.Request{Params: []byte(`{"account":"dave","userData":{"email":"legacy-alice@example.com"}}`)})
	if e, ok := err.(*jsonrpc.Error); !ok || e.Code != 400 {
		t.Fatalf("expected a 400 for a duplicate email, got %v", err)
	}
}
