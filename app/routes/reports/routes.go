package reports

import (
	"mms/app/routes/auth"

	"github.com/gofiber/fiber/v2"
)

func SetupReportRoutes(app *fiber.App) {
	// UI Routes
	app.Get("/reports", auth.AuthMiddleware, ShowReports)

	// API Routes
	reports := app.Group("/api/reports")
	reports.Use(auth.AuthMiddleware)

	reports.Get("/sales", GetSalesReportAPI)
	reports.Get("/expenses", GetExpenseReportAPI)
	reports.Get("/fleet", GetFleetReportAPI)
}
