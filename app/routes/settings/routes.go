package settings

import (
	"mms/app/routes/auth"

	"github.com/gofiber/fiber/v2"
)

func SetupSettingsRoutes(app *fiber.App) {
	app.Get("/settings", auth.AuthMiddleware, ShowSettings)
}
