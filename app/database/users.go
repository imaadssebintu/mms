package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"mms/app/models"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

func HashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), 14)
	return string(bytes), err
}

func GetUserByEmail(db *sql.DB, email string) (*models.User, error) {
	user := &models.User{}
	query := `SELECT id, email, password, first_name, last_name, email_confirmed, company_name, location, phone1, phone2, created_at, updated_at 
			  FROM users WHERE email = $1`

	err := db.QueryRow(query, email).Scan(
		&user.ID, &user.Email, &user.Password, &user.FirstName, &user.LastName,
		&user.EmailConfirmed, &user.CompanyName, &user.Location, &user.Phone1, &user.Phone2,
		&user.CreatedAt, &user.UpdatedAt,
	)

	if err != nil {
		return nil, err
	}
	return user, nil
}

func UpdateUserPassword(db *sql.DB, userID string, newHash string) error {
	query := "UPDATE users SET password = $1, updated_at = NOW() WHERE id = $2"
	_, err := db.Exec(query, newHash, userID)
	return err
}

func CreatePasswordResetToken(db *sql.DB, email, token string) error {
	// Delete any existing tokens for this email
	_, _ = db.Exec("DELETE FROM password_reset_tokens WHERE email = $1", email)

	query := "INSERT INTO password_reset_tokens (email, token, expires_at) VALUES ($1, $2, NOW() + INTERVAL '1 hour')"
	_, err := db.Exec(query, email, token)
	return err
}

func ValidatePasswordResetToken(db *sql.DB, token string) (string, error) {
	var email string
	query := "SELECT email FROM password_reset_tokens WHERE token = $1 AND used = false AND expires_at > NOW()"
	err := db.QueryRow(query, token).Scan(&email)
	if err != nil {
		return "", err
	}
	return email, nil
}

func MarkPasswordResetTokenAsUsed(db *sql.DB, token string) error {
	query := "UPDATE password_reset_tokens SET used = true WHERE token = $1"
	_, err := db.Exec(query, token)
	return err
}

func CreateUser(db *sql.DB, user *models.User) error {
	hashedPassword, err := HashPassword(user.Password)
	if err != nil {
		return err
	}

	query := `INSERT INTO users (email, password, first_name, last_name, company_name, location, phone1, phone2, updated_at)
			  VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
			  RETURNING id, created_at, updated_at`

	return db.QueryRow(query, user.Email, hashedPassword, user.FirstName, user.LastName, user.CompanyName, user.Location, user.Phone1, user.Phone2).Scan(
		&user.ID, &user.CreatedAt, &user.UpdatedAt,
	)
}

func UpdateUserProfile(db *sql.DB, userID string, updates map[string]interface{}) error {
	if len(updates) == 0 {
		return nil
	}

	// Build dynamic SET clause
	setClauses := make([]string, 0, len(updates))
	args := make([]interface{}, 0, len(updates)+1)
	i := 1

	allowedFields := map[string]string{
		"first_name":   "first_name",
		"last_name":    "last_name",
		"email":        "email",
		"phone1":       "phone1",
		"phone2":       "phone2",
		"company_name": "company_name",
		"location":     "location",
	}

	for field, col := range allowedFields {
		if val, ok := updates[field]; ok {
			setClauses = append(setClauses, fmt.Sprintf("%s = $%d", col, i))
			args = append(args, val)
			i++
		}
	}

	if len(setClauses) == 0 {
		return nil
	}

	// updated_at is stamped from the server clock with NOW() and therefore consumes no
	// placeholder. This clause previously emitted "updated_at = $i" and then appended userID
	// as that argument, so the user id was bound into the timestamp slot and the trailing
	// "WHERE id = $i+1" was left with nothing bound at all: PostgreSQL rejected the bind with
	// "got N parameters but the statement requires N+1" - the same bind-arity class as the
	// expense-listing defect - and every profile save returned HTTP 500. Emitting NOW() as a
	// literal and binding userID once, for the WHERE predicate only, keeps the statement's
	// declared parameter count equal to len(args) - the slice that is actually bound - by
	// construction. This is the idiom UpdateUserPassword above already uses.
	setClauses = append(setClauses, "updated_at = NOW()")
	args = append(args, userID)

	query := fmt.Sprintf("UPDATE users SET %s WHERE id = $%d", strings.Join(setClauses, ", "), len(args))
	_, err := db.Exec(query, args...)
	return err
}

func GetUserByID(db *sql.DB, userID string) (*models.User, error) {
	user := &models.User{}
	query := `SELECT id, email, password, first_name, last_name, email_confirmed, company_name, location, phone1, phone2, created_at, updated_at 
			  FROM users WHERE id = $1`

	err := db.QueryRow(query, userID).Scan(
		&user.ID, &user.Email, &user.Password, &user.FirstName, &user.LastName,
		&user.EmailConfirmed, &user.CompanyName, &user.Location, &user.Phone1, &user.Phone2,
		&user.CreatedAt, &user.UpdatedAt,
	)

	if err != nil {
		return nil, err
	}
	return user, nil
}

// GetFirstUserPreferences fetches the preferences from the first user in the database.
// Used by services that don't have a specific user context (e.g., background scheduler).
func GetFirstUserPreferences(db *sql.DB) (map[string]interface{}, error) {
	var prefsJSON []byte
	query := "SELECT COALESCE(preferences, '{}'::jsonb) FROM users ORDER BY created_at ASC LIMIT 1"
	err := db.QueryRow(query).Scan(&prefsJSON)
	if err != nil {
		return nil, err
	}

	var prefs map[string]interface{}
	if len(prefsJSON) > 0 {
		json.Unmarshal(prefsJSON, &prefs)
	}
	if prefs == nil {
		prefs = make(map[string]interface{})
	}
	return prefs, nil
}

// UpdateFirstUserPreferences updates the preferences for the first user in the database.
func UpdateFirstUserPreferences(db *sql.DB, prefs map[string]interface{}) error {
	prefsJSON, err := json.Marshal(prefs)
	if err != nil {
		return err
	}

	query := `UPDATE users SET preferences = $1, updated_at = NOW()
		WHERE id = (SELECT id FROM users ORDER BY created_at ASC LIMIT 1)`
	_, err = db.Exec(query, string(prefsJSON))
	return err
}

func GetUserPreferences(db *sql.DB, userID string) (map[string]interface{}, error) {
	var prefsJSON []byte
	query := "SELECT COALESCE(preferences, '{}'::jsonb) FROM users WHERE id = $1"
	err := db.QueryRow(query, userID).Scan(&prefsJSON)
	if err != nil {
		return nil, err
	}

	var prefs map[string]interface{}
	if len(prefsJSON) > 0 {
		json.Unmarshal(prefsJSON, &prefs)
	}
	if prefs == nil {
		prefs = make(map[string]interface{})
	}
	return prefs, nil
}

func UpdateUserPreferences(db *sql.DB, userID string, prefs map[string]interface{}) error {
	prefsJSON, err := json.Marshal(prefs)
	if err != nil {
		return err
	}

	query := "UPDATE users SET preferences = $1, updated_at = NOW() WHERE id = $2"
	_, err = db.Exec(query, string(prefsJSON), userID)
	return err
}

func VerifyUserPassword(db *sql.DB, userID, password string) bool {
	var hashedPassword string
	query := "SELECT password FROM users WHERE id = $1"
	err := db.QueryRow(query, userID).Scan(&hashedPassword)
	if err != nil {
		return false
	}
	err = bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(password))
	return err == nil
}
