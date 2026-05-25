package reports

import (
	"mms/app/routes/auth"

	"github.com/gofiber/fiber/v2"
)

func SetupReportRoutes(app *fiber.App) {
	app.Get("/reports", auth.AuthMiddleware, ShowReports)
}
