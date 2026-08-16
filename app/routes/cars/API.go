package cars

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"mms/app/services"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
)

// uuidPattern matches the canonical 8-4-4-4-12 hexadecimal UUID form PostgreSQL's
// gen_random_uuid() produces. Path identifiers are checked against it before they reach a
// uuid-typed column, because PostgreSQL aborts the statement with "invalid input syntax for type
// uuid" (SQLSTATE 22P02) on malformed input — and this file used to answer that by returning the
// driver's message, complete with SQLSTATE, to the caller.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func SellCarAPI(c *fiber.Ctx) error {
	carID := c.Params("id")

	var req struct {
		BuyerID         string                    `json:"buyer_id"`
		SalePrice       float64                   `json:"sale_price"`
		DownPayment     float64                   `json:"down_payment"`
		PaymentDeadline string                    `json:"payment_deadline"`
		Installments    []database.Installment    `json:"installments"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// Both identifiers are compared against uuid columns, so a malformed one aborts the
	// statement with "invalid input syntax for type uuid" (SQLSTATE 22P02) — a caller error this
	// handler reported as a server fault, and one whose message it used to hand back to the
	// caller verbatim. Reject them here, before the transaction opens.
	if !uuidPattern.MatchString(carID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}

	if req.BuyerID == "" {
		return c.Status(400).JSON(fiber.Map{"error": "Buyer is required"})
	}

	if !uuidPattern.MatchString(req.BuyerID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid buyer_id"})
	}

	if req.SalePrice <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "Sale price must be greater than 0"})
	}

	if req.DownPayment > req.SalePrice {
		return c.Status(400).JSON(fiber.Map{"error": "Down payment cannot exceed sale price"})
	}

	// Validate installments total does not exceed remaining balance
	remaining := req.SalePrice - req.DownPayment
	var installmentTotal float64
	for _, inst := range req.Installments {
		installmentTotal += inst.Amount
	}
	if installmentTotal > remaining {
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("Installment total (Ush %.0f) exceeds remaining balance (Ush %.0f)", installmentTotal, remaining)})
	}

	if err := database.SellCar(config.GetDB(), carID, req.BuyerID, req.SalePrice, req.DownPayment, req.PaymentDeadline, req.Installments); err != nil {
		if err == sql.ErrNoRows {
			return c.Status(400).JSON(fiber.Map{"error": "Car not found or already sold"})
		}
		// The driver's own message used to be concatenated into the response, publishing table
		// and column names, SQLSTATE text and — when the connection itself failed — the
		// deployment's database host and port to any authenticated caller. It belongs in the log.
		log.Printf("[CARS] SellCar failed (car_id=%q buyer_id=%q): %q", carID, req.BuyerID, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to process sale"})
	}

	msg := "Car sold successfully"
	if remaining > 0 && len(req.Installments) > 0 {
		msg = fmt.Sprintf("Car sold with partial payment. %d installment(s) created totalling Ush %.0f.", len(req.Installments), installmentTotal)
	} else if remaining > 0 {
		msg = fmt.Sprintf("Car sold with partial payment. A debt of Ush %.0f has been recorded for the remaining balance.", remaining)
	}

	return c.JSON(fiber.Map{"message": msg})
}

// Pagination bounds for the vehicles list. They exist because both values arrive from the query
// string: strconv.Atoi returns 0 for unparseable input and accepts negatives, so page=0 or
// page=abc produced a NEGATIVE offset, which PostgreSQL refuses outright with "OFFSET must not be
// negative" (SQLSTATE 2201X) and this handler reported as HTTP 500 — on a request that was simply
// malformed. The page ceiling stops (page-1)*limit overflowing back into a negative offset, which
// reproduces the same failure from the other direction.
const (
	defaultCarLimit = 20
	maxCarLimit     = 100
	maxCarPage      = 1 << 20
)

// maxSearchLen bounds the free-text search parameter, counted in CHARACTERS so the bound means
// the same thing here as the maxlength on the page's search box does.
const maxSearchLen = 200

// validSearch reports whether the free-text term is safe to bind.
//
// PostgreSQL refuses any text parameter carrying a NUL byte or a malformed UTF-8 sequence with
// "invalid byte sequence for encoding UTF8" (SQLSTATE 22021) at the bind step, before a single row
// is read, so ?search=%00 answered HTTP 500 on what is purely a malformed request - the same class
// the expense endpoint already rejects as a caller error. All three predicates are needed: a bare
// NUL is valid UTF-8 so utf8.ValidString accepts it, ContainsRune misses the overlong and
// truncated forms, and neither of them bounds length. The bound also caps how much
// caller-supplied text a failed request can write into the log line below.
func validSearch(search string) bool {
	return utf8.RuneCountInString(search) <= maxSearchLen &&
		!strings.ContainsRune(search, 0) && utf8.ValidString(search)
}

func GetCarsAPI(c *fiber.Ctx) error {
	search := c.Query("search", "")
	if !validSearch(search) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid search"})
	}
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 {
		page = 1
	}
	if page > maxCarPage {
		page = maxCarPage
	}
	limit, err := strconv.Atoi(c.Query("limit", strconv.Itoa(defaultCarLimit)))
	if err != nil || limit < 1 {
		limit = defaultCarLimit
	}
	if limit > maxCarLimit {
		limit = maxCarLimit
	}
	offset := (page - 1) * limit

	var sellable *bool
	if s := c.Query("sellable"); s != "" {
		b := s == "true"
		sellable = &b
	}

	clientID := c.Query("client_id", "")
	// The filter is compared against a uuid column, so a malformed value aborts the statement
	// with SQLSTATE 22P02 before a single row is read — a caller error, not a server fault.
	if clientID != "" && !uuidPattern.MatchString(clientID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid client_id"})
	}

	cars, total, err := database.GetAllCars(config.GetDB(), search, sellable, clientID, limit, offset)
	if err != nil {
		// This failure was silent on both sides: a generic body for the caller and nothing but
		// Fiber's access line in the log, so a vehicle row holding a NULL column was
		// indistinguishable from a database outage. The driver text is escaped because it can
		// quote a caller-supplied value back, and a CR or LF inside one would forge log lines.
		log.Printf("[CARS] GetAllCars failed (search=%q client_id=%q limit=%d offset=%d): %q", search, clientID, limit, offset, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch cars"})
	}

	return c.JSON(fiber.Map{
		"cars":     cars,
		"total":    total,
		"has_more": total > page*limit,
	})
}

func CreateCarAPI(c *fiber.Ctx) error {
	// Define a custom request struct to handle nested seller info
	type CreateCarRequest struct {
		models.Car
		SellerID      string `json:"seller_id"`
		SellerName    string `json:"seller_name"`
		SellerEmail   string `json:"seller_email"`
		SellerPhone   string `json:"seller_phone"`
		SellerAddress string `json:"seller_address"`
		IsNewSeller   bool   `json:"is_new_seller"`
	}

	req := new(CreateCarRequest)
	if err := c.BodyParser(req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// copy base fields to car model
	car := &req.Car

	// 1. Check if plate already exists to prevent 500 unique constraint error
	if car.NumberPlate != "" {
		db := config.GetDB()
		var count int
		err := db.QueryRow("SELECT COUNT(*) FROM cars WHERE number_plate = $1", car.NumberPlate).Scan(&count)
		if err == nil && count > 0 {
			return c.Status(400).JSON(fiber.Map{"error": "Asset with this Number Plate already exists in the system"})
		}
	}

	// 2. Handle Seller Logic
	if req.IsNewSeller && req.SellerName != "" {
		// PREVENT DUPLICATES: Check if client with same name and phone exists
		existing, err := database.GetClientByNameAndPhone(config.GetDB(), req.SellerName, req.SellerPhone)
		if err == nil && existing != nil {
			// Reuse existing client
			car.SellerID = &existing.ID
		} else {
			// Create new client
			seller := &models.Client{
				Name:    req.SellerName,
				Email:   req.SellerEmail,
				Phone:   req.SellerPhone,
				Address: req.SellerAddress,
				Notes:   "Auto-created as Seller for Car: " + car.Make + " " + car.Model,
			}

			if err := database.CreateClient(config.GetDB(), seller); err != nil {
				return c.Status(500).JSON(fiber.Map{"error": "Failed to create seller record"})
			}
			car.SellerID = &seller.ID
		}
	} else if req.SellerID != "" {
		car.SellerID = &req.SellerID
	}

	// 3. Create the Car
	if err := database.CreateCar(config.GetDB(), car); err != nil {
		// Same disclosure as the sale path above: the caller gets a generic message and the
		// driver detail is recorded server-side.
		log.Printf("[CARS] CreateCar failed (number_plate=%q): %q", car.NumberPlate, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to finalize asset registration"})
	}

	return c.Status(201).JSON(car)
}

func GetCarAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	// A malformed identifier is a caller error, and reporting it as "not found" hid a genuine
	// database failure behind the same 404: every error on this path answered 404, so an outage
	// looked exactly like a vehicle that does not exist.
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	car, err := database.GetCarByID(config.GetDB(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c.Status(404).JSON(fiber.Map{"error": "Car not found"})
		}
		log.Printf("[CARS] GetCarByID failed (id=%q): %q", id, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch vehicle"})
	}
	return c.JSON(car)
}

func SendAgreementEmailAPI(c *fiber.Ctx) error {
	carID := c.Params("id")

	// This handler returned the underlying error verbatim, so asking it for a malformed or
	// unknown vehicle published internals to any authenticated caller: "car not found: pq:
	// invalid input syntax for type uuid: \"not-a-uuid\" (22P02)" names the driver, the column
	// type and the SQLSTATE, and "car not found: sql: no rows in result set" names the data
	// layer. Both are answered here as what they are — caller errors — before any query runs or
	// with the right status afterwards, and the detail goes to the log instead of the response.
	if !uuidPattern.MatchString(carID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}

	if err := services.SendAgreementEmail(config.GetDB(), carID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c.Status(404).JSON(fiber.Map{"error": "Sale not found for this vehicle"})
		}
		// The error text is escaped rather than interpolated raw: it can carry values that came
		// from the request, and a CR or LF inside one would split this single event into several
		// physical log lines and let a caller forge log entries.
		log.Printf("[CARS] SendAgreementEmail failed (car_id=%q): %q", carID, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to send the sale agreement"})
	}

	return c.JSON(fiber.Map{"message": "Sale agreement sent to buyer via email"})
}
