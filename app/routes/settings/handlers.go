package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mms/app/config"
	"mms/app/database"
	"mms/app/routes/auth"
	"mms/app/services"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
)

// settingsFailure answers a failed settings write with the status the failure actually
// deserves, and keeps the driver's own text on the server side. It is shared by the write
// handlers below so they all classify alike.
//
// Two defects are closed here. UpdateReminderConfigAPI used to answer with
// "Failed to save reminder config: " + err.Error(), so the moment the database connection
// failed it published the connection target to any authenticated caller in the shape
// "dial tcp <db-host>:5432: connect: no route to host" — the deployment's own database
// host and port, handed to anyone holding a session. And the profile handler, whose own
// version of that leak had already been replaced by a generic body plus a log line, logged
// unconditionally: a duplicate e-mail (SQLSTATE 23505), a name longer than its column
// (22001) or a NUL byte inside one (22021) each came back as HTTP 500 and each wrote a log
// line, so an authenticated client both read its own mistake as a server fault and could
// fill the log by repeating it.
//
// Classification follows writeFailure in app/routes/expenses/API.go, which this project
// already uses for exactly this purpose:
//
//   - A driver error in SQLSTATE class 22 (data exception — a value too long for its
//     column, a malformed byte sequence) or class 23 (integrity constraint violation — a
//     value that is already taken) means the submitted data was unacceptable, so the
//     caller receives 400 with the curated message the handler supplies. Only the class is
//     inspected; the driver's own text never reaches the caller.
//   - Anything else is a genuine server fault: the caller still receives the unchanged
//     generic message, but the driver error is written to the log first, so a failure
//     cannot vanish the way the original /expenses failure did.
//
// Caller errors stay out of the log on purpose, mirroring the same decision in the
// expenses handlers: the diagnostic line is the signal that something is wrong with the
// SERVER, and a client sending an unacceptable value must not be able to fill the log
// with it.
//
// The driver's message is written with %q rather than %v, and that is not cosmetic. A pq error
// quotes the offending value back verbatim — `pq: invalid input syntax for type uuid:
// "<value>" (22P02)` — so a value carrying a carriage return and newline split this single
// event into several physical log lines, and anything after the break was indistinguishable
// from a genuine entry: a caller could write `[SETTINGS] ...` lines of their own choosing into
// the log this application is diagnosed from. Quoting escapes CR, LF and every other control
// character, so one event is always exactly one line. The same treatment is applied to every
// log site in this file and in the request-facing handlers of the other route packages.
func settingsFailure(c *fiber.Ctx, op, detail string, err error, callerMessage, serverMessage string) error {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		switch pqErr.Code.Class() {
		case "22", "23":
			return c.Status(400).JSON(fiber.Map{"error": callerMessage})
		}
	}
	log.Printf("[SETTINGS] %s failed (%s): %q", op, detail, err.Error())
	return c.Status(500).JSON(fiber.Map{"error": serverMessage})
}

// emailPattern bounds the one caller-supplied value in this file that leaves the
// application again as mail. users.email is the recipient SendPasswordResetEmail
// interpolates into an SMTP header, and the column accepted anything at all: an address
// carrying a carriage return or newline was stored verbatim — the shape an SMTP
// header-injection attempt takes, blocked today only by the standard library's own
// validateLine rather than by this application — and a value that is not an address at
// all was accepted silently, locking the account out of password recovery with no feedback
// at save time. The pattern requires a single @ with a dotted domain and no whitespace,
// control character or header-significant punctuation on either side, which is what the
// settings page's own <input type="email"> already enforces in the browser; this makes the
// two layers agree instead of trusting the browser.
var emailPattern = regexp.MustCompile(`^[^\s@<>",;:\\]+@[^\s@<>",;:\\.]+(\.[^\s@<>",;:\\.]+)+$`)

// maxEmailLen is the width of the users.email column (VARCHAR(255)). Rejecting an
// over-long address here answers a caller error without a database round trip.
const maxEmailLen = 255

// maxPreferencesBytes bounds the JSON document one caller may store in users.preferences.
// The column is JSONB and carries no width, so PUT /api/settings/preferences accepted a
// multi-megabyte object and persisted it — an unbounded write into the very row
// AuthMiddleware reads on every authenticated request. The panel itself stores a handful
// of scalar keys plus the reminder-config object, which together are well under a
// kilobyte, so this bound is three orders of magnitude clear of legitimate use while
// removing the unbounded case.
const maxPreferencesBytes = 64 * 1024

func ShowSettings(c *fiber.Ctx) error {
	user := c.Locals("user")
	return c.Render("settings", fiber.Map{
		"Title":       "System Settings",
		"CurrentPage": "settings",
		"User":        user,
	})
}

func UpdateProfileAPI(c *fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req struct {
		FirstName   string `json:"first_name"`
		LastName    string `json:"last_name"`
		Email       string `json:"email"`
		Phone1      string `json:"phone1"`
		CompanyName string `json:"company_name"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// Surrounding whitespace is stripped before a value is judged present or written. A field
	// holding only spaces passed the "is it empty" test below, so it was saved and then
	// displayed as blank - a name that reads as missing everywhere in the interface while the
	// save reported success. An empty field continues to mean "leave this one alone" rather
	// than "clear it", which is the behaviour the form has always had and the only safe reading
	// of a partial submission.
	firstName := strings.TrimSpace(req.FirstName)
	lastName := strings.TrimSpace(req.LastName)
	email := strings.TrimSpace(req.Email)
	phone1 := strings.TrimSpace(req.Phone1)
	companyName := strings.TrimSpace(req.CompanyName)

	// The address is validated before anything is written, because it is the only field
	// here that is later used as an SMTP recipient and header value. A malformed address
	// was accepted and persisted, and one containing CR or LF was persisted with the line
	// break intact.
	if email != "" {
		if utf8.RuneCountInString(email) > maxEmailLen || !emailPattern.MatchString(email) {
			return c.Status(400).JSON(fiber.Map{"error": "Enter a valid email address"})
		}
	}

	updates := make(map[string]interface{})
	if firstName != "" {
		updates["first_name"] = firstName
	}
	if lastName != "" {
		updates["last_name"] = lastName
	}
	if email != "" {
		updates["email"] = email
	}
	if phone1 != "" {
		updates["phone1"] = phone1
	}
	if companyName != "" {
		updates["company_name"] = companyName
	}

	// A submission carrying nothing to save is a caller error, not a success. Every field being
	// absent produced an empty update map, which UpdateUserProfile correctly treats as a no-op
	// and reports no error for - so this handler answered 200 "Profile updated successfully"
	// and the interface raised its success toast while the database was never touched. The user
	// was told their details had been saved when they had not been.
	if len(updates) == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "Enter at least one detail to update"})
	}

	if err := database.UpdateUserProfile(config.GetDB(), userID, updates); err != nil {
		// Classify instead of reporting every failure as a server fault. The previous
		// response embedded err.Error() verbatim, which published database internals —
		// table and column names, SQLSTATE text and parameter counts — to anyone who could
		// reach the endpoint; replacing that with a generic body and a log line fixed the
		// disclosure but logged the caller's own mistakes too, so a value the column simply
		// cannot hold produced both a misleading 500 and a log entry the caller controlled
		// the timing of.
		return settingsFailure(c, "UpdateUserProfile",
			fmt.Sprintf("user_id=%q fields=%d", userID, len(updates)), err,
			"Those profile details could not be saved. Check the values and try again.",
			"Failed to update profile")
	}

	// Refetch the updated user
	user, err := database.GetUserByID(config.GetDB(), userID)
	if err != nil {
		log.Printf("[SETTINGS] GetUserByID after profile update failed (user_id=%q): %q", userID, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Profile updated but failed to fetch fresh data"})
	}

	return c.JSON(fiber.Map{
		"message": "Profile updated successfully",
		"user":    user,
	})
}

func UpdatePasswordAPI(c *fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// Validate inputs
	if req.CurrentPassword == "" || req.NewPassword == "" {
		return c.Status(400).JSON(fiber.Map{"error": "All password fields are required"})
	}

	if req.NewPassword != req.ConfirmPassword {
		return c.Status(400).JSON(fiber.Map{"error": "New passwords do not match"})
	}

	// One policy for both places a password can be set. Six characters with no other
	// requirement was the weaker of the two rules this application applied, and the reset
	// endpoint applied none at all; sharing auth.ValidatePasswordPolicy means the rule cannot
	// drift apart again, and it also rejects a value longer than bcrypt's 72-byte input limit
	// rather than silently ignoring the tail.
	if msg := auth.ValidatePasswordPolicy(req.NewPassword); msg != "" {
		return c.Status(400).JSON(fiber.Map{"error": msg})
	}

	// Verify current password
	if !database.VerifyUserPassword(config.GetDB(), userID, req.CurrentPassword) {
		return c.Status(401).JSON(fiber.Map{"error": "Current password is incorrect"})
	}

	// Hash new password
	hashedPassword, err := database.HashPassword(req.NewPassword)
	if err != nil {
		// Both remaining failures on this path were silent: a password change that did not
		// take left the operator with a generic message and left the log with nothing but
		// Fiber's access line, which is the same blindness that made the original /expenses
		// failure impossible to diagnose. The password itself is never logged — only the
		// error and the user the request was made for.
		log.Printf("[SETTINGS] HashPassword failed (user_id=%q): %q", userID, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to hash password"})
	}

	// Update password
	if err := database.UpdateUserPassword(config.GetDB(), userID, hashedPassword); err != nil {
		return settingsFailure(c, "UpdateUserPassword", fmt.Sprintf("user_id=%q", userID), err,
			"That password could not be saved. Choose a different one and try again.",
			"Failed to update password")
	}

	// Changing a password has to end every OTHER session, which is exactly what a person doing
	// it expects: before this, tokens issued with the old credential stayed valid for the rest
	// of their 24-hour life, so changing the password did nothing to an intruder who already
	// held one. Retiring the account's token generation invalidates them all — including the
	// one this request arrived with — so a replacement is minted immediately for the caller,
	// which keeps the person who made the change signed in on this device only.
	version, err := database.IncrementUserTokenVersion(config.GetDB(), userID)
	if err != nil {
		log.Printf("[SETTINGS] failed to revoke existing sessions after password change (user_id=%q): %q", userID, err.Error())
		return c.JSON(fiber.Map{"message": "Password updated successfully"})
	}

	if user, err := database.GetUserByID(config.GetDB(), userID); err != nil {
		log.Printf("[SETTINGS] GetUserByID after password change failed (user_id=%q): %q", userID, err.Error())
	} else if token, err := auth.GenerateJWT(user.ID, user.Email, user.FirstName, user.LastName, []string{"admin"}, version); err != nil {
		log.Printf("[SETTINGS] failed to issue a replacement session token after password change (user_id=%q): %q", userID, err.Error())
	} else {
		auth.SetSessionCookie(c, token)
	}

	return c.JSON(fiber.Map{"message": "Password updated successfully"})
}

func GetPreferencesAPI(c *fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	prefs, err := database.GetUserPreferences(config.GetDB(), userID)
	if err != nil {
		// This read failed silently before: the panel fell back to its defaults and the
		// server recorded nothing, so a database outage was indistinguishable from a user
		// who had never saved a preference.
		log.Printf("[SETTINGS] GetUserPreferences failed (user_id=%q): %q", userID, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch preferences"})
	}

	return c.JSON(fiber.Map{
		"preferences": prefs,
	})
}

func UpdatePreferencesAPI(c *fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req struct {
		Preferences map[string]interface{} `json:"preferences"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// Bound the document before it is stored. The endpoint replaces users.preferences
	// wholesale, and with no bound a single caller could persist a multi-megabyte object
	// into the row every authenticated request reads. Encoding here also rejects a document
	// that cannot be serialised at all, which the repository would otherwise discover only
	// after the request had been accepted.
	encoded, err := json.Marshal(req.Preferences)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid preferences"})
	}
	if len(encoded) > maxPreferencesBytes {
		return c.Status(400).JSON(fiber.Map{"error": "Preferences are too large to save"})
	}

	if err := database.UpdateUserPreferences(config.GetDB(), userID, req.Preferences); err != nil {
		return settingsFailure(c, "UpdateUserPreferences",
			fmt.Sprintf("user_id=%q bytes=%d", userID, len(encoded)), err,
			"Those preferences could not be saved.", "Failed to save preferences")
	}

	return c.JSON(fiber.Map{"message": "Preferences saved successfully"})
}

func GetReminderConfigAPI(c *fiber.Ctx) error {
	cfg := services.GetReminderConfig()

	return c.JSON(fiber.Map{
		"reminder_config": fiber.Map{
			"upcoming_days":       cfg.UpcomingDays,
			"cooldown_hours":      cfg.CooldownHours,
			"check_interval_mins": cfg.CheckIntervalMins,
			"email_alerts":        cfg.EmailAlerts,
		},
	})
}

func UpdateReminderConfigAPI(c *fiber.Ctx) error {
	var req struct {
		UpcomingDays      int  `json:"upcoming_days"`
		CooldownHours     int  `json:"cooldown_hours"`
		CheckIntervalMins int  `json:"check_interval_mins"`
		EmailAlerts       bool `json:"email_alerts"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// Validate
	if req.UpcomingDays < 1 {
		req.UpcomingDays = 1
	}
	if req.CooldownHours < 1 {
		req.CooldownHours = 1
	}
	if req.CheckIntervalMins < 5 {
		req.CheckIntervalMins = 5
	}

	cfg := services.ReminderConfig{
		UpcomingDays:      req.UpcomingDays,
		CooldownHours:     req.CooldownHours,
		CheckIntervalMins: req.CheckIntervalMins,
		EmailAlerts:       req.EmailAlerts,
	}

	if err := services.UpdateReminderConfig(cfg); err != nil {
		// The error text used to be concatenated into the response body. This call ends in a
		// database write, so when the connection failed the caller was handed the driver's
		// own message — "dial tcp <db-host>:5432: connect: no route to host" — which
		// published the deployment's database host and port to anyone holding a session.
		// The detail now goes to the log only, exactly as the profile handler above does.
		return settingsFailure(c, "UpdateReminderConfig",
			fmt.Sprintf("upcoming_days=%d cooldown_hours=%d check_interval_mins=%d email_alerts=%t",
				cfg.UpcomingDays, cfg.CooldownHours, cfg.CheckIntervalMins, cfg.EmailAlerts),
			err, "Those reminder settings could not be saved.", "Failed to save reminder config")
	}

	return c.JSON(fiber.Map{"message": "Reminder configuration saved successfully"})
}

func RefreshUserAPI(c *fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	user, err := database.GetUserByID(config.GetDB(), userID)
	if err != nil {
		// Worth recording rather than swallowing, and for two different reasons: a database
		// outage on this path previously left no trace at all, and sql.ErrNoRows here means
		// the request carried a session for a user id that no row owns, which is precisely
		// the anomaly the log should show. The id comes from a signed token rather than from
		// the query string, so it is not a value a caller can vary freely.
		log.Printf("[SETTINGS] GetUserByID failed (user_id=%q): %q", userID, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch user data"})
	}

	return c.JSON(fiber.Map{"user": user})
}
