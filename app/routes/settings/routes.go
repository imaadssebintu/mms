package settings

import (
	"mms/app/routes/auth"

	"github.com/gofiber/fiber/v2"
)

func SetupSettingsRoutes(app *fiber.App) {
	// UI Route
	app.Get("/settings", auth.AuthMiddleware, ShowSettings)

	// API Routes
	api := app.Group("/api/settings")
	api.Use(auth.AuthMiddleware)

	api.Put("/profile", UpdateProfileAPI)
	api.Put("/password", UpdatePasswordAPI)
	api.Get("/preferences", GetPreferencesAPI)
	api.Put("/preferences", UpdatePreferencesAPI)
	api.Get("/refresh-user", RefreshUserAPI)
	api.Get("/reminder-config", GetReminderConfigAPI)
	api.Put("/reminder-config", UpdateReminderConfigAPI)
}
