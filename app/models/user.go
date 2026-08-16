package models

import (
	"time"
)

type User struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	// The stored bcrypt hash must never cross the API boundary. "omitempty" reads as though
	// it suppressed this field, but it only omits an EMPTY string, and every value the field
	// actually holds is a populated $2b$ hash — so the credential was serialised in full by
	// every handler that answers with a user: POST /auth/login, GET /auth/me/,
	// GET /api/settings/refresh-user and PUT /api/settings/profile. Each of those handed an
	// offline-crackable hash to the client, the login response doing so on every sign-in.
	// "-" removes the field from JSON in both directions, which costs nothing here because
	// the hash only ever travels between PostgreSQL and this struct: it is populated by
	// GetUserByEmail/GetUserByID, read by CheckPasswordHash and HashPassword, and never
	// parsed from a request body — LoginAPI and the settings handlers decode into their own
	// request structs, so no code path binds JSON into this type.
	Password       string `json:"-"`
	FirstName      string `json:"first_name"`
	LastName       string `json:"last_name"`
	EmailConfirmed bool   `json:"email_confirmed"`
	CompanyName    string `json:"company_name"`
	Location       string `json:"location"`
	Phone1         string `json:"phone1"`
	Phone2         string `json:"phone2"`
	// TokenVersion mirrors users.token_version. Every session token carries the value that was
	// current when it was issued, and AuthMiddleware compares the two, so incrementing the
	// column revokes every token issued before the increment — which is what gives signing out
	// and changing a password the power to end other sessions. It is an internal counter and
	// carries no meaning for a client, so it stays out of JSON in both directions.
	TokenVersion int       `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}
