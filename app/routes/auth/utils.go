package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

// minSecretLen is the shortest JWT_SECRET this application will accept. HS256 keys shorter
// than the hash output add nothing to the security of the signature and invite brute force,
// so a value below this bound is treated as absent rather than trusted.
const minSecretLen = 32

// jwtSecret signs and verifies every session token.
//
// It used to fall back to a short, human-readable literal committed to this repository
// whenever JWT_SECRET was unset — which is how the deployment actually ran. The value itself
// is deliberately not reproduced here, so that a secret scan of this tree stays clean and the
// retired key is not carried forward into new copies of the source; it is recoverable from
// version history if an incident review needs it. Anyone who could read the source could
// therefore mint a token for any user id
// and any claim set and be accepted as that user: a forged token presented as the jwt_token
// cookie or as a Bearer header returned HTTP 200 from /auth/me/ and from every authenticated
// page and API, with the handler echoing the attacker's own claims back as the signed-in
// identity. The fallback is gone. When JWT_SECRET is absent or too short the process mints a
// cryptographically random key instead, which fails closed: no token signed with a
// source-derived string can validate. The trade-off is stated in the warning below — a random
// key is regenerated on restart, so sessions do not survive a process restart until a real
// JWT_SECRET is provided.
var jwtSecret = loadJWTSecret()

// loadJWTSecret resolves the signing key from the environment, falling back to a random key
// rather than to a hardcoded one. It is called exactly once, during package initialisation.
func loadJWTSecret() []byte {
	if secret := os.Getenv("JWT_SECRET"); len(secret) >= minSecretLen {
		return []byte(secret)
	} else if secret != "" {
		log.Printf("[AUTH] JWT_SECRET is shorter than %d characters and was ignored; generating a random signing key for this process", minSecretLen)
	} else {
		log.Printf("[AUTH] JWT_SECRET is not set; generating a random signing key for this process. Sessions will not survive a restart until JWT_SECRET is configured")
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		// crypto/rand failing means the platform has no usable entropy source. Continuing
		// with a predictable key would recreate exactly the vulnerability this function
		// exists to remove, so refuse to start instead.
		log.Fatalf("[AUTH] unable to generate a signing key: %v", err)
	}
	return []byte(base64.StdEncoding.EncodeToString(key))
}

type Claims struct {
	UserID    string   `json:"user_id"`
	Email     string   `json:"email"`
	FirstName string   `json:"first_name"`
	LastName  string   `json:"last_name"`
	Roles     []string `json:"roles"`
	// TokenVersion carries the value of users.token_version that was current when the token
	// was issued. AuthMiddleware compares it against the stored column on every request, so
	// incrementing that column revokes every token issued before the increment. Without it a
	// token stayed valid for its full 24 hours no matter what happened in between: signing
	// out and resetting the password both left previously issued tokens working, so a stolen
	// cookie could not be invalidated by any action available to the account owner.
	TokenVersion int `json:"tv"`
	jwt.RegisteredClaims
}

func GenerateJWT(userID, email, firstName, lastName string, roles []string, tokenVersion int) (string, error) {
	claims := &Claims{
		UserID:       userID,
		Email:        email,
		FirstName:    firstName,
		LastName:     lastName,
		Roles:        roles,
		TokenVersion: tokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(jwtSecret)
}

func ValidateJWT(tokenString string) (*Claims, error) {
	// The signing method is pinned and an expiry is required. The key function returns a
	// symmetric key, so accepting whatever "alg" the token declares would let a caller choose
	// the verification algorithm — the classic algorithm-confusion attack — and accepting a
	// token with no exp claim would issue a session that never ends.
	token, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		return jwtSecret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())

	if err != nil {
		return nil, err
	}

	if claims, ok := token.Claims.(*Claims); ok && token.Valid {
		return claims, nil
	}

	return nil, errors.New("invalid token")
}

func CheckPasswordHash(password, hash string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	return err == nil
}

// dummyHash is a real bcrypt hash, at the cost HashPassword uses, of a value nobody holds. It
// exists so that a sign-in for an address that owns no account performs the same work a
// sign-in for an existing account does — see ConsumePasswordTimingBudget.
const dummyHash = "$2a$14$loJPW3XRBNOMtGjL9cfPOOHwPgkmKIFzQg5PsoPOZoSX9aGZffA0O"

// loginFailureBudget is the wall-clock time every REJECTED sign-in takes, measured from the
// start of the handler. bcrypt at this project's cost sits comfortably inside it, so a failure
// answers after the same interval whether the address exists or not.
const loginFailureBudget = 1200 * time.Millisecond

// ConsumePasswordTimingBudget performs one bcrypt comparison against a fixed hash and
// discards the result.
//
// Without it the login endpoint answered a request for an unknown address as soon as the row
// lookup missed, while a request for a known address paid for a full bcrypt comparison first.
// The gap was large and stable enough to read as an oracle — roughly 1ms against roughly 67ms
// in measurement — so anyone could enumerate which addresses hold accounts by timing alone.
// Calling this on the miss path makes the miss path do the same work as the hit path.
func ConsumePasswordTimingBudget(password string) {
	_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(password))
}

// PadLoginFailure holds a rejected sign-in open until the fixed budget above has elapsed.
//
// The dummy comparison alone equalises the work but not the clock: accounts whose hash was
// written by an older tool carry a lower bcrypt cost, so their comparison finishes sooner and
// the difference is still readable as "this address exists". Padding every rejection to one
// constant interval removes the remaining signal without weakening anything, and the auth rate
// limiter bounds how often it can be provoked.
func PadLoginFailure(start time.Time) {
	if remaining := loginFailureBudget - time.Since(start); remaining > 0 {
		time.Sleep(remaining)
	}
}

// Password policy bounds. The lower bound is a real minimum rather than the six characters the
// settings panel used to ask for, and the upper bound is not cosmetic: bcrypt truncates its
// input at 72 bytes, so a longer passphrase would have its tail silently ignored and a user
// could sign in with a prefix of the value they chose.
const (
	minPasswordLen = 10
	maxPasswordLen = 72
)

// ValidatePasswordPolicy reports why a password is unacceptable, or "" when it is acceptable.
//
// The reset-password endpoint applied no policy at all — "abc" was accepted and stored as the
// account's new credential — and the settings panel asked only for six characters. Both now
// share this one rule set, so a password that cannot be set in one place cannot be set in the
// other either. The requirements are stated in full in the returned message, because a message
// that only says "invalid" leaves the user guessing.
func ValidatePasswordPolicy(password string) string {
	if len(password) > maxPasswordLen {
		return "Password must be 72 characters or fewer"
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		}
	}
	// Count runes, not bytes, so an accented or non-Latin passphrase is measured the way its
	// author would count it.
	if len([]rune(password)) < minPasswordLen || !hasLetter || !hasDigit ||
		strings.ContainsRune(password, 0) {
		return "Password must be at least 10 characters and include a letter and a number"
	}
	return ""
}
