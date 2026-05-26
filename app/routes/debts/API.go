package debts

import (
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"strconv"

	"github.com/gofiber/fiber/v2"
)

func GetDebtsAPI(c *fiber.Ctx) error {
	search := c.Query("search", "")
	page, _ := strconv.Atoi(c.Query("page", "1"))
	limit, _ := strconv.Atoi(c.Query("limit", "8"))
	offset := (page - 1) * limit
	clientID := c.Query("client_id", "")

	debts, total, err := database.GetDebts(config.GetDB(), search, clientID, limit, offset)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch debts"})
	}

	return c.JSON(fiber.Map{
		"debts":    debts,
		"total":    total,
		"has_more": total > page*limit,
	})
}

func CreateDebtAPI(c *fiber.Ctx) error {
	debt := new(models.Debt)
	if err := c.BodyParser(debt); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if debt.Status == "" {
		debt.Status = "pending"
	}

	if err := database.CreateDebt(config.GetDB(), debt); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to create debt"})
	}

	return c.Status(201).JSON(debt)
}

func GetDebtAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	clientID := c.Query("client_id", "")

	debts, _, err := database.GetDebts(config.GetDB(), "", clientID, 1, 0)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch debt"})
	}

	for _, d := range debts {
		debtMap := d.(map[string]interface{})
		if debtMap["id"] == id {
			return c.JSON(debtMap)
		}
	}
	return c.Status(404).JSON(fiber.Map{"error": "Debt not found"})
}

func UpdateDebtAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	debt := new(models.Debt)
	if err := c.BodyParser(debt); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if err := database.UpdateDebt(config.GetDB(), id, debt); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to update debt"})
	}

	return c.JSON(fiber.Map{"message": "Debt updated successfully"})
}

func DeleteDebtAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if err := database.DeleteDebt(config.GetDB(), id); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to delete debt"})
	}
	return c.JSON(fiber.Map{"message": "Debt deleted successfully"})
}
