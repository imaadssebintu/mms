package expenses

import (
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
)

func CreateExpenseAPI(c *fiber.Ctx) error {
	expense := new(models.Expense)
	if err := c.BodyParser(expense); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if expense.Date.IsZero() {
		expense.Date = time.Now()
	}

	if err := database.CreateExpense(config.GetDB(), expense); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to create expense"})
	}

	return c.Status(201).JSON(expense)
}

func GetCarExpensesAPI(c *fiber.Ctx) error {
	carID := c.Params("car_id")
	expenses, err := database.GetExpensesByCarID(config.GetDB(), carID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch expenses"})
	}
	return c.JSON(expenses)
}

func GetExpensesAPI(c *fiber.Ctx) error {
	search := c.Query("search", "")
	page, _ := strconv.Atoi(c.Query("page", "1"))
	limit, _ := strconv.Atoi(c.Query("limit", "20"))
	offset := (page - 1) * limit
	clientID := c.Query("client_id", "")

	expenses, total, err := database.GetAllExpenses(config.GetDB(), search, clientID, limit, offset)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch expenses"})
	}

	return c.JSON(fiber.Map{
		"expenses": expenses,
		"total":    total,
		"has_more": total > page*limit,
	})
}

func GetExpenseAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	expense, err := database.GetExpenseByID(config.GetDB(), id)
	if err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Expense not found"})
	}
	return c.JSON(expense)
}

func UpdateExpenseAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	var data map[string]interface{}
	if err := c.BodyParser(&data); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	expense := new(models.Expense)
	if date, ok := data["date"]; ok {
		if dateStr, ok := date.(string); ok {
			parsed, err := time.Parse("2006-01-02", dateStr[:10])
			if err == nil {
				expense.Date = parsed
			}
		}
	}
	if amount, ok := data["amount"]; ok {
		expense.Amount = amount.(float64)
	}
	if cat, ok := data["category"]; ok {
		expense.Category = cat.(string)
	}
	if desc, ok := data["description"]; ok {
		expense.Description = desc.(string)
	}
	if carID, ok := data["car_id"]; ok {
		if cid, ok := carID.(string); ok && cid != "" {
			expense.CarID = &cid
		}
	}
	if clientID, ok := data["client_id"]; ok {
		if cid, ok := clientID.(string); ok && cid != "" {
			expense.ClientID = &cid
		}
	}

	if err := database.UpdateExpense(config.GetDB(), id, expense); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to update expense"})
	}
	return c.JSON(fiber.Map{"message": "Expense updated successfully"})
}

func DeleteExpenseAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if err := database.DeleteExpense(config.GetDB(), id); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to delete expense"})
	}
	return c.JSON(fiber.Map{"message": "Expense deleted successfully"})
}
