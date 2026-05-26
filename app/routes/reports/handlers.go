package reports

import (
	"mms/app/config"
	"mms/app/database"

	"github.com/gofiber/fiber/v2"
)

func ShowReports(c *fiber.Ctx) error {
	user := c.Locals("user")
	return c.Render("reports", fiber.Map{
		"Title":       "Analytics & Reports",
		"CurrentPage": "reports",
		"User":        user,
	})
}

func GetSalesReportAPI(c *fiber.Ctx) error {
	from := c.Query("from", "")
	to := c.Query("to", "")
	report, err := database.GetSalesReport(config.GetDB(), from, to)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch sales report"})
	}
	return c.JSON(report)
}

func GetExpenseReportAPI(c *fiber.Ctx) error {
	from := c.Query("from", "")
	to := c.Query("to", "")
	report, err := database.GetExpenseReport(config.GetDB(), from, to)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch expense report"})
	}
	return c.JSON(report)
}

func GetFleetReportAPI(c *fiber.Ctx) error {
	from := c.Query("from", "")
	to := c.Query("to", "")
	report, err := database.GetFleetReport(config.GetDB(), from, to)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch fleet report"})
	}
	return c.JSON(report)
}
