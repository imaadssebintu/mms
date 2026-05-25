package cars

import (
	"github.com/gofiber/fiber/v2"
)

func ShowCars(c *fiber.Ctx) error {
	user := c.Locals("user")
	return c.Render("cars", fiber.Map{
		"Title":       "Fleet Management",
		"CurrentPage": "cars",
		"User":        user,
	})
}

