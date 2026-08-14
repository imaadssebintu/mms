package expenses

import (
	"log"
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
)

// uuidPattern matches the canonical 8-4-4-4-12 hexadecimal UUID form produced by
// PostgreSQL's gen_random_uuid(). Query-string identifiers are checked against it
// before they reach a uuid-typed column, because PostgreSQL aborts the statement
// with "invalid input syntax for type uuid" (SQLSTATE 22P02) on malformed input —
// a caller error that used to be reported as HTTP 500.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// maxSearchLen bounds the accepted length, in bytes, of the free-text search
// parameter. No column width bounds it: GetAllExpenses matches the term with ILIKE
// against expenses.category (VARCHAR(100)), cars.number_plate (VARCHAR(20)) and
// clients.name (VARCHAR(200)), but also against expenses.description, which is TEXT
// and therefore unbounded. Two hundred bytes is the width of the widest bounded
// column, so no term that could fully match one is rejected, and the expenses
// page's own search box carries a maxlength of the same figure. The bound matters
// because the term is echoed verbatim into the diagnostic log line in
// GetExpensesAPI below: without it a single failed request can write an unbounded
// amount of caller-supplied text into the server log.
const maxSearchLen = 200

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
	// Pagination inputs come straight from the query string and cannot be trusted:
	// strconv.Atoi yields 0 for non-numeric input and accepts negative numbers, so page
	// and limit are each checked and clamped separately below. An unparseable or sub-one
	// page falls back to 1, because (page-1)*limit would otherwise be negative and
	// PostgreSQL refuses a negative OFFSET outright with "OFFSET must not be negative"
	// (SQLSTATE 2201X), which surfaced as HTTP 500. An unparseable or sub-one limit falls
	// back to 20, because a negative LIMIT is refused the same way and a limit of 0
	// returns no rows while still leaving the has_more expression below true for every
	// page. A limit above 100 is capped to bound the work one request can ask for.
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 {
		page = 1
	}
	limit, err := strconv.Atoi(c.Query("limit", "20"))
	if err != nil || limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	// The clamps above establish page >= 1, but they do not stop the multiplications
	// that follow from overflowing: strconv.Atoi accepts the whole int64 range, and
	// (page-1)*limit then wraps to a NEGATIVE offset, reproducing the very "OFFSET
	// must not be negative" (SQLSTATE 2201X) HTTP 500 those clamps exist to prevent
	// (page=9223372036854775807 with limit=100 yielded offset -200, and
	// page=92233720368547760 yielded offset -9223372036854775716). The has_more
	// product at the end of this handler wraps for the same reason and would report a
	// nonsensical flag to the page's infinite-scroll observer. Bounding page keeps
	// both products within a 32-bit int for every permitted limit — and therefore on
	// any GOARCH — while a page this far beyond the end returns no rows either way, so
	// no reachable request changes behaviour.
	const maxPage = 1 << 20
	if page > maxPage {
		page = maxPage
	}
	offset := (page - 1) * limit
	clientID := c.Query("client_id", "")
	if clientID != "" && !uuidPattern.MatchString(clientID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid client_id"})
	}
	// The search term is bound straight into the ILIKE parameter, and PostgreSQL
	// refuses any text parameter carrying a NUL byte or a malformed UTF-8 sequence
	// with "invalid byte sequence for encoding UTF8" (SQLSTATE 22021) at the bind
	// step, before a single row is examined. That made ?search=%00 (and the
	// overlong-encoded %C0%80 form, which fasthttp decodes verbatim, and a bare %FF)
	// the last caller-supplied input still able to return HTTP 500 from this endpoint.
	// Reject it as the caller error it is, the same way the malformed client_id above
	// is rejected, and before any database round trip or log write. All three
	// predicates are needed: a bare NUL is technically valid UTF-8 so utf8.ValidString
	// accepts it, ContainsRune misses the overlong and truncated forms, and neither of
	// them bounds length.
	if len(search) > maxSearchLen || strings.ContainsRune(search, 0) || !utf8.ValidString(search) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid search"})
	}

	expenses, total, err := database.GetAllExpenses(config.GetDB(), search, clientID, limit, offset)
	if err != nil {
		// Log the underlying driver error before collapsing it into a generic 500.
		// The original code discarded err, which is why this failure was only ever
		// observable as a browser console message and never appeared in the logs.
		log.Printf("[EXPENSES] GetAllExpenses failed (search=%q client_id=%q limit=%d offset=%d): %v", search, clientID, limit, offset, err)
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

	// The body is decoded into map[string]interface{}, so every field arrives as an
	// untyped value and its Go type is entirely caller-controlled. The conversions
	// below used to be unchecked — a single-value type assertion for amount, category
	// and description, and a dateStr[:10] slice with no length check — so a body such
	// as {"amount":"abc"} or {"date":"abc"} panicked. Fiber's recover middleware then
	// returned the raw runtime message ("interface conversion: interface {} is string,
	// not float64", "slice bounds out of range [:10] with length 3") to the caller,
	// leaking Go internals in response to what is simply a malformed request. Each
	// field is now shape-checked and a mismatch is reported as the caller error it is,
	// using the same 400 body CreateExpenseAPI already returns for the same class of
	// input. A well-typed body reaches database.UpdateExpense exactly as before.
	expense := new(models.Expense)
	if date, ok := data["date"]; ok {
		dateStr, isString := date.(string)
		// Accept both the bare 2006-01-02 form and any longer timestamp whose first
		// ten characters carry the date, which is what the expenses page sends via
		// new Date(...).toISOString(). Anything shorter cannot be sliced at all.
		if !isString || len(dateStr) < 10 {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		// A parse failure must not fall through: database.UpdateExpense writes
		// expense.Date unconditionally, so leaving it at Go's zero value silently
		// overwrote the stored row with a year-1 timestamp and still answered 200.
		parsed, err := time.Parse("2006-01-02", dateStr[:10])
		if err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		expense.Date = parsed
	}
	if amount, ok := data["amount"]; ok {
		// JSON numbers decode to float64; anything else (string, bool, null, array,
		// object) is a caller error rather than a server fault.
		value, isNumber := amount.(float64)
		if !isNumber {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		expense.Amount = value
	}
	if cat, ok := data["category"]; ok {
		value, isString := cat.(string)
		if !isString {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		expense.Category = value
	}
	if desc, ok := data["description"]; ok {
		value, isString := desc.(string)
		if !isString {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		expense.Description = value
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
