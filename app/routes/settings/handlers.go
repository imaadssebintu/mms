package settings

import (
	"log"
	"mms/app/config"
	"mms/app/database"
	"mms/app/services"

	"github.com/gofiber/fiber/v2"
)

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

	updates := make(map[string]interface{})
	if req.FirstName != "" {
		updates["first_name"] = req.FirstName
	}
	if req.LastName != "" {
		updates["last_name"] = req.LastName
	}
	if req.Email != "" {
		updates["email"] = req.Email
	}
	if req.Phone1 != "" {
		updates["phone1"] = req.Phone1
	}
	if req.CompanyName != "" {
		updates["company_name"] = req.CompanyName
	}

	if err := database.UpdateUserProfile(config.GetDB(), userID, updates); err != nil {
		// Log the underlying driver error with request context instead of returning it to
		// the caller. The previous response embedded err.Error() verbatim, which published
		// database internals — table and column names, SQLSTATE text and parameter counts —
		// to anyone who could reach the endpoint, while leaving no server-side record to
		// diagnose from.
		log.Printf("[SETTINGS] UpdateUserProfile failed (user_id=%q fields=%d): %v", userID, len(updates), err)
		return c.Status(500).JSON(fiber.Map{"error": "Failed to update profile"})
	}

	// Refetch the updated user
	user, err := database.GetUserByID(config.GetDB(), userID)
	if err != nil {
		log.Printf("[SETTINGS] GetUserByID after profile update failed (user_id=%q): %v", userID, err)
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

	if len(req.NewPassword) < 6 {
		return c.Status(400).JSON(fiber.Map{"error": "New password must be at least 6 characters"})
	}

	// Verify current password
	if !database.VerifyUserPassword(config.GetDB(), userID, req.CurrentPassword) {
		return c.Status(401).JSON(fiber.Map{"error": "Current password is incorrect"})
	}

	// Hash new password
	hashedPassword, err := database.HashPassword(req.NewPassword)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to hash password"})
	}

	// Update password
	if err := database.UpdateUserPassword(config.GetDB(), userID, hashedPassword); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to update password"})
	}

	return c.JSON(fiber.Map{"message": "Password updated successfully"})
}

func GetPreferencesAPI(c *fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	prefs, err := database.GetUserPreferences(config.GetDB(), userID)
	if err != nil {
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

	if err := database.UpdateUserPreferences(config.GetDB(), userID, req.Preferences); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to save preferences"})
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
		UpcomingDays       int  `json:"upcoming_days"`
		CooldownHours      int  `json:"cooldown_hours"`
		CheckIntervalMins  int  `json:"check_interval_mins"`
		EmailAlerts        bool `json:"email_alerts"`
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
		return c.Status(500).JSON(fiber.Map{"error": "Failed to save reminder config: " + err.Error()})
	}

	return c.JSON(fiber.Map{"message": "Reminder configuration saved successfully"})
}

func RefreshUserAPI(c *fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	user, err := database.GetUserByID(config.GetDB(), userID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch user data"})
	}

	return c.JSON(fiber.Map{"user": user})
}
