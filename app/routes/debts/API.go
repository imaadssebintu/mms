package debts

import (
	"database/sql"
	"errors"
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
	"github.com/lib/pq"
)

// uuidPattern matches the canonical 8-4-4-4-12 hexadecimal UUID form produced by
// PostgreSQL's gen_random_uuid(). Every identifier this package accepts from a caller is
// compared against a uuid column, and PostgreSQL aborts the statement with "invalid input
// syntax for type uuid" (SQLSTATE 22P02) before it examines a single row - a caller error
// that every handler here used to report as HTTP 500. Checking the shape first keeps a
// malformed identifier in the 4xx range where the client can act on it, and keeps the
// driver's own text out of the response.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Pagination bounds for the receivables list. The default limit is 8 because that is what
// the page's own loader requests; the cap bounds the work one request can demand; and the
// page bound exists because strconv.Atoi accepts the whole int64 range, so (page-1)*limit
// would otherwise WRAP to a negative offset and reproduce the very "OFFSET must not be
// negative" failure the clamps exist to prevent. Both products stay inside a 32-bit int for
// every permitted limit, so the arithmetic is safe on any GOARCH, and a page this far
// beyond the end returns no rows either way.
const (
	defaultDebtLimit = 8
	maxDebtLimit     = 100
	maxDebtPage      = 1 << 20
)

// maxSearchLen bounds the free-text search term in CHARACTERS, matching the maxlength the
// page's own filter box carries. The term is matched with ILIKE against clients.name
// (VARCHAR(200)) and cars.number_plate (VARCHAR(20)), so 200 characters is the width of the
// widest column a term could fully match. The bound also limits how much caller-supplied
// text a failed request can write into the diagnostic log line below.
const maxSearchLen = 200

// maxPaymentScale is the number of fractional digits the money columns hold: remaining_balance
// and transactions.amount are both numeric(15,2). PostgreSQL silently ROUNDS a value carrying
// more rather than refusing it, so a sub-cent payment would be accepted, altered, and then
// reported back to the caller in its original form - and a fraction of a cent cannot be
// settled against a balance that has none.
const maxPaymentScale = 2

// validSearch reports whether a search term can be bound as a text parameter. PostgreSQL
// refuses any text parameter carrying a NUL byte or a malformed UTF-8 sequence with "invalid
// byte sequence for encoding UTF8" (SQLSTATE 22021) at the bind step, before a single row is
// examined, which made ?search=%00 able to return HTTP 500 from a read endpoint. All three
// predicates are needed: a bare NUL is technically valid UTF-8 so utf8.ValidString accepts
// it, ContainsRune misses the overlong and truncated forms, and neither bounds length. The
// length predicate counts runes so the bound means the same thing here as in the browser.
func validSearch(search string) bool {
	return utf8.RuneCountInString(search) <= maxSearchLen &&
		!strings.ContainsRune(search, 0) &&
		utf8.ValidString(search)
}

// paginate reads page and limit from the query string and returns them with the derived
// offset, clamped so no combination of caller input can produce a negative or overflowing
// offset. strconv.Atoi yields 0 for non-numeric input and accepts negative numbers, and
// both cases used to reach PostgreSQL: page=0, page=-3 and page=abc each produced a negative
// OFFSET (SQLSTATE 2201X) and HTTP 500, while limit=0 returned no rows yet still left the
// has_more expression true for every page, so the page's infinite-scroll observer requested
// the same empty page forever without ever erroring.
func paginate(c *fiber.Ctx) (int, int, int) {
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 {
		page = 1
	}
	if page > maxDebtPage {
		page = maxDebtPage
	}
	limit, err := strconv.Atoi(c.Query("limit", strconv.Itoa(defaultDebtLimit)))
	if err != nil || limit < 1 {
		limit = defaultDebtLimit
	}
	if limit > maxDebtLimit {
		limit = maxDebtLimit
	}
	return page, limit, (page - 1) * limit
}

// amountScale reports how many digits follow the decimal point in v.
//
// strconv.FormatFloat with a precision of -1 produces the shortest decimal string that
// parses back to exactly v, which is the only representation that answers "does this figure
// need more than two decimal places?". Inspecting the float arithmetically misreports
// ordinary two-decimal money, because v*100 for 123.45 is 12344.999999999998 in binary
// floating point, and the 'f' format never emits an exponent so a value as small as 1e-07 is
// counted as the seven decimals it is rather than as none.
func amountScale(v float64) int {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}

// serverFailure records a genuine server fault and answers with an unchanged generic body.
//
// Every handler in this file used to answer a failed repository call with HTTP 500 and
// nothing else: no log line, and in four places the driver's or service's own error text
// echoed straight back to the caller. That combination is the worst of both - the operator
// saw a failure with no diagnosis available anywhere, while an attacker learned the schema
// from the response. The driver text now goes to the log only, and it is escaped with %q so
// a caller-controlled value that reached the message cannot inject a newline and forge a
// second log line.
func serverFailure(c *fiber.Ctx, op, detail string, err error, message string) error {
	log.Printf("[DEBTS] %s failed (%s): %q", op, detail, err.Error())
	return c.Status(500).JSON(fiber.Map{"error": message})
}

// writeFailure classifies a failed write the way the expense endpoints do, so the status
// reflects whose fault the failure is.
//
//   - sql.ErrNoRows is what UpdateDebt and DeleteDebt return when the statement affected no
//     row, i.e. the record is simply not there -> 404, which is also what a repeated delete
//     from a second tab deserves rather than "the server is broken".
//   - A driver error in SQLSTATE class 22 (data exception) or 23 (integrity constraint
//     violation - a client_id or car_id pointing at no row) means the submitted data was
//     unacceptable -> 400. Only the class is read; the driver's text never reaches the caller.
//   - Anything else is a genuine fault, logged by serverFailure with the generic body.
//
// Caller errors stay out of the log deliberately: the diagnostic line means something is
// wrong with the SERVER, and a client sending a bad id must not be able to fill the log.
func writeFailure(c *fiber.Ctx, op, id string, err error, message string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return c.Status(404).JSON(fiber.Map{"error": "Debt not found"})
	}
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		switch pqErr.Code.Class() {
		case "22", "23":
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
	}
	return serverFailure(c, op, "id="+id, err, message)
}

// allowedDebtStatuses is the status vocabulary this system actually uses, which is wider than
// the three values the page's own control offers.
//
// The list was drawn from the data and the schema rather than from the form: "active" is the
// column's DEFAULT (init.sql), "defaulted" is carried by live rows, and "paid" is the single
// value every query in the codebase treats specially - the totals, the overdue counts and the
// reminder selection are all written as `status != 'paid'`. Validating against only the
// form's three options would have rejected a legitimate update to an existing "active" or
// "defaulted" receivable, so the guard is deliberately no narrower than the vocabulary in
// use. What it does stop is an arbitrary string: the column is a bare VARCHAR(50), so a
// nonsense value stored successfully and then fell through every comparison in the UI, giving
// a row that read as neither settled nor outstanding while still counting as a debtor.
var allowedDebtStatuses = map[string]bool{
	"pending":   true,
	"active":    true,
	"partial":   true,
	"paid":      true,
	"defaulted": true,
}

// validDebtFields reports the first caller error in a create or update body, or "" when the
// body is storable. Each check mirrors a constraint the database would otherwise enforce by
// aborting the statement, which is what used to turn a malformed request into HTTP 500.
func validDebtFields(d *models.Debt) string {
	if !uuidPattern.MatchString(d.ClientID) {
		return "Invalid client_id"
	}
	if !uuidPattern.MatchString(d.CarID) {
		return "Invalid car_id"
	}
	if d.RemainingBalance < 0 {
		return "Remaining balance cannot be negative"
	}
	if d.RemainingBalance > maxAmount {
		return "Remaining balance out of range"
	}
	if amountScale(d.RemainingBalance) > maxPaymentScale {
		return "Remaining balance must have at most 2 decimal places"
	}
	if d.PaymentDeadline.IsZero() {
		return "Payment deadline is required"
	}
	if !allowedDebtStatuses[d.Status] {
		return "Invalid status"
	}
	return ""
}

// maxAmount is the largest value numeric(15,2) can hold: thirteen digits before the point
// and two after. A larger figure reached PostgreSQL and was rejected with "numeric field
// overflow" (SQLSTATE 22003) after the row had been offered for insertion, which the
// handlers reported as a server fault although it is a caller error.
const maxAmount = 9999999999999.99

func GetDebtsAPI(c *fiber.Ctx) error {
	search := c.Query("search", "")
	if !validSearch(search) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid search"})
	}
	page, limit, offset := paginate(c)
	clientID := c.Query("client_id", "")
	if clientID != "" && !uuidPattern.MatchString(clientID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid client_id"})
	}

	debts, total, err := database.GetDebts(config.GetDB(), search, clientID, limit, offset)
	if err != nil {
		return serverFailure(c, "GetDebts",
			"search="+strconv.Quote(search)+" client_id="+strconv.Quote(clientID)+" limit="+strconv.Itoa(limit)+" offset="+strconv.Itoa(offset),
			err, "Failed to fetch debts")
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
	// A receivable with no next payment date is scheduled by its deadline; the column is
	// written unconditionally, so leaving the zero value there stored a year-1 timestamp
	// that sorts before every real row in the list's ORDER BY next_payment_date.
	if debt.NextPaymentDate.IsZero() {
		debt.NextPaymentDate = debt.PaymentDeadline
	}
	if msg := validDebtFields(debt); msg != "" {
		return c.Status(400).JSON(fiber.Map{"error": msg})
	}

	if err := database.CreateDebt(config.GetDB(), debt); err != nil {
		return writeFailure(c, "CreateDebt", debt.ClientID, err, "Failed to create debt")
	}

	return c.Status(201).JSON(debt)
}

func GetDebtAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	clientID := c.Query("client_id", "")
	if clientID != "" && !uuidPattern.MatchString(clientID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid client_id"})
	}

	debts, _, err := database.GetDebts(config.GetDB(), "", clientID, maxDebtLimit, 0)
	if err != nil {
		return serverFailure(c, "GetDebt", "id="+id, err, "Failed to fetch debt")
	}

	for _, d := range debts {
		debtMap, ok := d.(map[string]interface{})
		if !ok {
			continue
		}
		if debtMap["id"] == id {
			return c.JSON(debtMap)
		}
	}
	return c.Status(404).JSON(fiber.Map{"error": "Debt not found"})
}

func UpdateDebtAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	debt := new(models.Debt)
	if err := c.BodyParser(debt); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}
	if debt.Status == "" {
		debt.Status = "pending"
	}
	if debt.NextPaymentDate.IsZero() {
		debt.NextPaymentDate = debt.PaymentDeadline
	}
	// UpdateDebt writes every column unconditionally, so a field the body omits is not left
	// alone - it is overwritten with Go's zero value. Validating the whole record is what
	// stops a partial body answering 200 while replacing a live receivable's client, vehicle
	// and deadline with empty values.
	if msg := validDebtFields(debt); msg != "" {
		return c.Status(400).JSON(fiber.Map{"error": msg})
	}

	if err := database.UpdateDebt(config.GetDB(), id, debt); err != nil {
		return writeFailure(c, "UpdateDebt", id, err, "Failed to update debt")
	}

	return c.JSON(fiber.Map{"message": "Debt updated successfully"})
}

func DeleteDebtAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	if err := database.DeleteDebt(config.GetDB(), id); err != nil {
		return writeFailure(c, "DeleteDebt", id, err, "Failed to delete debt")
	}
	return c.JSON(fiber.Map{"message": "Debt deleted successfully"})
}

func GetDebtPaymentsAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}

	payments, err := database.GetDebtPayments(config.GetDB(), id)
	if err != nil {
		return serverFailure(c, "GetDebtPayments", "id="+id, err, "Failed to fetch payment history")
	}

	return c.JSON(fiber.Map{
		"payments": payments,
		"total":    len(payments),
	})
}

func RecordDebtPaymentAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}

	var req struct {
		Amount float64 `json:"amount"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if req.Amount <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "Payment amount must be greater than 0"})
	}
	// A payment finer than a cent cannot be represented by either the balance or the
	// transaction it creates: PostgreSQL rounds it into numeric(15,2) instead of refusing
	// it, so the amount recorded against the receivable would differ from the amount the
	// caller was told was accepted, and the difference would sit in the balance forever.
	if amountScale(req.Amount) > maxPaymentScale {
		return c.Status(400).JSON(fiber.Map{"error": "Payment amount must have at most 2 decimal places"})
	}
	if req.Amount > maxAmount {
		return c.Status(400).JSON(fiber.Map{"error": "Payment amount out of range"})
	}

	if err := database.RecordDebtPayment(config.GetDB(), id, req.Amount); err != nil {
		// The repository reports the three ways a payment can be the CALLER's fault with
		// sentinel errors, so they are answered in the 4xx range with a curated message
		// instead of the 500 carrying err.Error() that this handler used to return - which
		// both misreported an overpayment as a server fault and echoed internal text.
		switch {
		case errors.Is(err, database.ErrDebtNotFound):
			return c.Status(404).JSON(fiber.Map{"error": "Debt not found"})
		case errors.Is(err, database.ErrPaymentNotPositive):
			return c.Status(400).JSON(fiber.Map{"error": "Payment amount must be greater than 0"})
		case errors.Is(err, database.ErrPaymentExceedsBalance):
			return c.Status(400).JSON(fiber.Map{"error": "Payment amount exceeds the remaining balance"})
		}
		return writeFailure(c, "RecordDebtPayment", id, err, "Failed to record payment")
	}

	return c.JSON(fiber.Map{"message": "Payment recorded successfully"})
}

func SendDebtReminderAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}

	message, err := services.SendManualDebtReminder(id)
	if err != nil {
		// The service's error text names the debt lookup, the SMTP host and the driver
		// failure verbatim; it belongs in the log, not in a response body. A receivable that
		// does not exist is the caller's error rather than a fault.
		if errors.Is(err, sql.ErrNoRows) {
			return c.Status(404).JSON(fiber.Map{"error": "Debt not found"})
		}
		// A client with no email address is a request the data cannot satisfy, not a fault:
		// keep the actionable wording the operator needs, since it names only their own data.
		if errors.Is(err, services.ErrClientHasNoEmail) {
			return c.Status(400).JSON(fiber.Map{"error": "This client has no email address on record"})
		}
		return serverFailure(c, "SendManualDebtReminder", "id="+id, err, "Failed to send reminder")
	}

	return c.JSON(fiber.Map{"message": message})
}

func SendOverdueStatementsAPI(c *fiber.Ctx) error {
	message, err := services.SendOverdueStatements(config.GetDB())
	if err != nil {
		return serverFailure(c, "SendOverdueStatements", "bulk", err, "Failed to send overdue statements")
	}

	return c.JSON(fiber.Map{"message": message})
}
