package settings

import (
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
