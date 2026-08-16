package auth

import (
	"database/sql"
	"log"
	"mms/app/config"
	"mms/app/database"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

func ShowLoginPage(c *fiber.Ctx) error {
	return c.Render("auth/login", fiber.Map{
		"Title": "Login",
	}, "layouts/empty")
}

func LoginAPI(c *fiber.Ctx) error {
	// The clock starts before any work, because every REJECTED sign-in is held open for one
	// fixed interval measured from here. See PadLoginFailure: without it the endpoint answered
	// an unknown address roughly sixty times faster than a known one with a wrong password,
	// which is a usable account-enumeration oracle.
	start := time.Now()

	type LoginRequest struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}

	var req LoginRequest
	if err := c.BodyParser(&req); err != nil {
		if c.Get("Content-Type") == "application/x-www-form-urlencoded" {
			return c.Redirect("/auth/login?error=Invalid+request")
		}
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
	}

	user, err := database.GetUserByEmail(config.GetDB(), req.Email)
	if err != nil {
		if err == sql.ErrNoRows {
			// Do the work a real comparison would have done, then answer at the same moment a
			// real rejection would have. Both halves are needed: the comparison equalises the
			// CPU cost, and the padding equalises the clock for accounts whose stored hash
			// carries a lower bcrypt cost than this application writes.
			ConsumePasswordTimingBudget(req.Password)
			PadLoginFailure(start)
			if c.Get("Content-Type") == "application/x-www-form-urlencoded" {
				return c.Redirect("/auth/login?error=Invalid+credentials")
			}
			return c.Status(401).JSON(fiber.Map{"error": "Invalid credentials"})
		}
		// A sign-in that fails for a server-side reason answered "Database error" and
		// recorded nothing at all, so the operator could not tell a database outage from a
		// bad password and the log held only Fiber's access line — the same blindness that
		// made the original /expenses failure impossible to diagnose. Only the error is
		// written: the submitted address is deliberately kept out of the line, because it is
		// caller-supplied on an unauthenticated endpoint and nobody should be able to choose
		// what goes into the log. A missing account is not this branch; it is handled as 401
		// immediately above, so this line cannot be provoked by an ordinary caller.
		log.Printf("[AUTH] GetUserByEmail failed during login: %q", err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Database error"})
	}

	if !CheckPasswordHash(req.Password, user.Password) {
		PadLoginFailure(start)
		if c.Get("Content-Type") == "application/x-www-form-urlencoded" {
			return c.Redirect("/auth/login?error=Invalid+credentials")
		}
		return c.Status(401).JSON(fiber.Map{"error": "Invalid credentials"})
	}

	// For MMS, we'll assume an 'admin' role for now
	roles := []string{"admin"}

	// The token carries the account's current revocation counter, so it stops being accepted
	// the moment that counter moves (sign-out, password reset, password change).
	token, err := GenerateJWT(user.ID, user.Email, user.FirstName, user.LastName, roles, user.TokenVersion)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to generate token"})
	}

	SetSessionCookie(c, token)

	if c.Get("Content-Type") == "application/x-www-form-urlencoded" {
		return c.Redirect("/dashboard")
	}

	return c.JSON(fiber.Map{
		"message": "Login successful",
		"user":    user,
	})
}

// secureCookies reports whether the session cookie should carry the Secure attribute, decided
// from the request rather than hardcoded.
//
// The cookie was written with Secure: false unconditionally, so a session token would travel over
// plain HTTP even on a deployment that had TLS — and hardcoding it to true instead would make
// sign-in impossible on this deployment, which answers on HTTP today. Deriving it per request
// means the flag is set exactly when it can be honoured: the moment the application is reached
// over TLS (directly or through a terminating proxy), the token stops being sent in clear text.
func secureCookies(c *fiber.Ctx) bool {
	if c.Protocol() == "https" {
		return true
	}
	return strings.EqualFold(c.Get("X-Forwarded-Proto"), "https")
}

// SetSessionCookie writes the session cookie for a freshly issued token.
//
// Three separate places issue a token — sign-in, password reset and the settings password
// change — and each used to spell the cookie out for itself, so an attribute corrected in one
// place stayed wrong in the others. One writer keeps them identical.
func SetSessionCookie(c *fiber.Ctx, token string) {
	c.Cookie(&fiber.Cookie{
		Name:     "jwt_token",
		Value:    token,
		Expires:  time.Now().Add(24 * time.Hour),
		HTTPOnly: true,
		Secure:   secureCookies(c),
		SameSite: "Lax",
	})
}

// ClearSessionCookie removes the session cookie, matching the attributes used to set it so the
// browser recognises it as the same cookie.
func ClearSessionCookie(c *fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name:     "jwt_token",
		Value:    "",
		Expires:  time.Now().Add(-time.Hour),
		HTTPOnly: true,
		Secure:   secureCookies(c),
		SameSite: "Lax",
	})
}

func LogoutAPI(c *fiber.Ctx) error {
	// Signing out used to clear this browser's copy of the cookie and nothing else, so the
	// token itself stayed valid for the rest of its 24-hour life: anyone holding a copy —
	// captured from a shared machine, a proxy log or a backup — remained signed in, and the
	// person who pressed "sign out" had no way to stop them. Retiring the account's whole token
	// generation is what makes the action mean what it says. It runs before the cookie is
	// cleared so a failure cannot leave the caller looking signed out while still holding a
	// working token.
	if tokenString := c.Cookies("jwt_token"); tokenString != "" {
		if claims, err := ValidateJWT(tokenString); err == nil {
			if _, err := database.IncrementUserTokenVersion(config.GetDB(), claims.UserID); err != nil {
				// The caller is still signed out of this browser; the log records that the
				// wider revocation did not land, which is the part an operator must know.
				log.Printf("[AUTH] failed to revoke tokens on logout: %q", err.Error())
			}
		}
	}

	ClearSessionCookie(c)

	return c.Redirect("/auth/login")
}

func ForgotPasswordAPI(c *fiber.Ctx) error {
	type ForgotPasswordRequest struct {
		Email string `json:"email" form:"email"`
	}

	var req ForgotPasswordRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
	}

	// This endpoint answers the same way for every address, whether or not it owns an account.
	// It used to answer 404 "Email not found" for an unknown address and 200 for a known one,
	// which turned an unauthenticated endpoint into an account directory: anyone could submit a
	// list of addresses and read back which ones belong to this system. The three failure modes
	// below (token generation, storage, delivery) are recorded in the log and answered with the
	// same success message, because they are all server-side problems and their presence or
	// absence would otherwise leak exactly what the generic response is hiding — a delivery
	// failure only ever happens for an address that DOES exist.
	const genericMessage = "If that email address has an account, a password reset link is on its way."

	user, err := database.GetUserByEmail(config.GetDB(), req.Email)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Printf("[AUTH] GetUserByEmail failed during password recovery: %q", err.Error())
		}
		return c.JSON(fiber.Map{"message": genericMessage})
	}

	resetToken, err := GenerateResetToken()
	if err != nil {
		log.Printf("[AUTH] GenerateResetToken failed during password recovery: %q", err.Error())
		return c.JSON(fiber.Map{"message": genericMessage})
	}

	if err := database.CreatePasswordResetToken(config.GetDB(), user.Email, resetToken); err != nil {
		log.Printf("[AUTH] CreatePasswordResetToken failed during password recovery: %q", err.Error())
		return c.JSON(fiber.Map{"message": genericMessage})
	}

	if err := SendPasswordResetEmail(user.Email, resetToken, c.Get("Host")); err != nil {
		log.Printf("[AUTH] SendPasswordResetEmail failed during password recovery: %q", err.Error())
	}

	return c.JSON(fiber.Map{"message": genericMessage})
}

func ResetPasswordAPI(c *fiber.Ctx) error {
	type ResetPasswordRequest struct {
		Token       string `json:"token" form:"token"`
		NewPassword string `json:"new_password" form:"new_password"`
	}

	var req ResetPasswordRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
	}

	// The new credential is checked BEFORE the token is spent. This endpoint applied no rule at
	// all, so a three-character password was accepted and stored as the account's credential —
	// weaker than the six characters the settings panel asked for, on the one path an
	// unauthenticated caller can reach. Both paths now share ValidatePasswordPolicy, so a
	// password that cannot be set in one cannot be set in the other.
	if msg := ValidatePasswordPolicy(req.NewPassword); msg != "" {
		return c.Status(400).JSON(fiber.Map{"error": msg})
	}

	// Validate token and get email
	email, err := database.ValidatePasswordResetToken(config.GetDB(), req.Token)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid or expired reset token"})
	}

	// Get user by email
	user, err := database.GetUserByEmail(config.GetDB(), email)
	if err != nil {
		log.Printf("[AUTH] GetUserByEmail failed during password reset: %q", err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Password could not be reset"})
	}

	// Hash new password
	hashedPassword, err := database.HashPassword(req.NewPassword)
	if err != nil {
		log.Printf("[AUTH] HashPassword failed during password reset: %q", err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to hash password"})
	}

	// Update password
	if err := database.UpdateUserPassword(config.GetDB(), user.ID, hashedPassword); err != nil {
		log.Printf("[AUTH] UpdateUserPassword failed during password reset: %q", err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to update password"})
	}

	// A reset is the action taken when a credential is believed compromised, so every session
	// opened with the old one has to end. Incrementing the revocation counter retires all
	// outstanding tokens for this account; previously they all kept working, which meant an
	// intruder who already held a token was undisturbed by the victim resetting the password.
	if _, err := database.IncrementUserTokenVersion(config.GetDB(), user.ID); err != nil {
		log.Printf("[AUTH] failed to revoke existing sessions after password reset: %q", err.Error())
	}

	// Mark token as used
	if err := database.MarkPasswordResetTokenAsUsed(config.GetDB(), req.Token); err != nil {
		log.Printf("[AUTH] failed to mark reset token as used: %q", err.Error())
	}

	return c.JSON(fiber.Map{"message": "Password reset successfully"})
}

func ShowForgotPasswordPage(c *fiber.Ctx) error {
	return c.Render("auth/forgot-password", fiber.Map{
		"Title": "Forgot Password",
	}, "layouts/empty")
}

func ShowResetPasswordPage(c *fiber.Ctx) error {
	token := c.Query("token")
	if token == "" {
		return c.Redirect("/auth/login")
	}
	return c.Render("auth/reset-password", fiber.Map{
		"Title": "Reset Password",
		"Token": token,
	}, "layouts/empty")
}

func GetMeAPI(c *fiber.Ctx) error {
	user := c.Locals("user")
	return c.JSON(fiber.Map{"user": user})
}
