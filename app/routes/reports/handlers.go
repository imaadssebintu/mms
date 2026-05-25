package reports

import (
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
