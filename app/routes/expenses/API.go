package expenses

import (
	"database/sql"
	"errors"
	"log"
	"math"
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
)

// isForeignKeyViolation reports whether err is PostgreSQL's foreign_key_violation, raised
// when a write names a car_id or client_id that no row owns. The class code is the only
// way to tell that apart from a genuine server fault, and the distinction matters because
// the two belong in different status ranges. lib/pq is already this project's driver, so
// reading its error type adds no dependency.
func isForeignKeyViolation(err error) bool {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return pqErr.Code == "23503"
	}
	return false
}

// uuidPattern matches the canonical 8-4-4-4-12 hexadecimal UUID form produced by
// PostgreSQL's gen_random_uuid(). Query-string identifiers are checked against it
// before they reach a uuid-typed column, because PostgreSQL aborts the statement
// with "invalid input syntax for type uuid" (SQLSTATE 22P02) on malformed input —
// a caller error that used to be reported as HTTP 500.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// maxSearchLen bounds the accepted length of the free-text search parameter, counted
// in CHARACTERS rather than bytes. The unit matters: the expenses page's search box
// carries maxlength="200", which HTML also counts in characters, and a byte bound
// rejected ordinary input that box itself accepts - 101 accented letters are 202
// bytes, 200 of them are 400, and 200 Japanese characters are 600. Those requests
// came back 400, which made the page throw and paint its "the ledger service did not
// respond correctly" panel over what was really a length rule the user could not
// have seen. Counting runes makes the two layers agree: a rune occupies one or two
// of the UTF-16 units maxlength counts, so a term that box accepts can never exceed
// 200 runes and can no longer be rejected here.
//
// No column width bounds the term either: GetAllExpenses matches it with ILIKE
// against expenses.category (VARCHAR(100)), cars.number_plate (VARCHAR(20)) and
// clients.name (VARCHAR(200)), but also against expenses.description, which is TEXT
// and therefore unbounded. Two hundred characters is the width of the widest bounded
// column, so no term that could fully match one is rejected. The bound still matters
// because the term is echoed verbatim into the diagnostic log line in GetExpensesAPI
// below, and 200 runes is at most 800 bytes: a failed request cannot write an
// unbounded amount of caller-supplied text into the server log.
const maxSearchLen = 200

// writeFailure answers a failed create/update/delete with the status the failure
// actually deserves, and is shared by the write handlers so they classify alike.
//
// All three used to return HTTP 500 for every error the repository handed back,
// which told an API client the server was broken when the request was at fault: a
// repeated DELETE of a row another tab had already removed, an id that matches no
// row, and a car_id or client_id that is a well-formed UUID but references nothing
// all came back as "Failed to update/delete expense". The three cases are distinct:
//
//   - sql.ErrNoRows is what UpdateExpense and DeleteExpense return when the
//     statement affected no row, i.e. the record is simply not there -> 404,
//     matching the body GetExpenseAPI already returns for the same condition.
//   - A driver error in SQLSTATE class 22 (data exception - a value too long for
//     its column, a numeric overflow) or class 23 (integrity constraint violation -
//     a foreign key pointing at no row) means the submitted data was unacceptable
//     -> 400, reusing the same body a malformed body already gets. Only the class
//     is inspected; the driver's own text never reaches the caller.
//   - Anything else is a genuine server fault -> the caller still receives the
//     unchanged generic message, but the driver error is now written to the log
//     first, so it cannot vanish the way the original /expenses failure did.
//
// Caller errors stay out of the log on purpose: the diagnostic line is the signal
// that something is wrong with the SERVER, and a client sending a bad id must not
// be able to fill the log with it. This mirrors the malformed-client_id guard in
// GetExpensesAPI, which also rejects without logging.
func writeFailure(c *fiber.Ctx, op, id string, err error, message string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return c.Status(404).JSON(fiber.Map{"error": "Expense not found"})
	}
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		switch pqErr.Code.Class() {
		case "22", "23":
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
	}
	log.Printf("[EXPENSES] %s failed (id=%q): %q", op, id, err.Error())
	return c.Status(500).JSON(fiber.Map{"error": message})
}

// maxAmount is the largest value the amount column can hold: it is numeric(15,2), so
// thirteen digits before the point and two after. A request carrying more than that
// reached PostgreSQL and was rejected with "numeric field overflow" (SQLSTATE 22003)
// AFTER the row had been offered for insertion, which the handlers below reported as a
// server fault. It is a caller error, and it is cheaper to answer here.
const maxAmount = 9999999999999.99

// maxTextLen bounds the free-text fields a write carries. description is TEXT and
// therefore unbounded in the schema, so this is the practical limit on one request rather
// than a column width; category is VARCHAR(100) and is bounded separately below.
const (
	maxTextLen     = 10000
	maxCategoryLen = 100
)

// validText reports whether a caller-supplied string is storable. PostgreSQL refuses any
// text parameter carrying a NUL byte or a malformed UTF-8 sequence with "invalid byte
// sequence for encoding UTF8" (SQLSTATE 22021) at the bind step, and refuses an over-long
// value for a bounded column with "value too long" (22001); both used to surface from the
// write paths as HTTP 500 even though nothing about them is a server fault. All three
// predicates are needed: a bare NUL is valid UTF-8 so utf8.ValidString accepts it,
// ContainsRune misses the overlong and truncated forms, and neither of them bounds length.
func validText(value string, maxLen int) bool {
	return len(value) <= maxLen && !strings.ContainsRune(value, 0) && utf8.ValidString(value)
}

// maxAmountScale is the number of fractional digits the amount column can hold: it is
// numeric(15,2). PostgreSQL does not reject a value carrying more - it rounds it half-up
// to fit - so a request was accepted, silently altered, and then echoed back to the caller
// in its ORIGINAL form. 123.456789 was answered 201 with "amount":123.456789 while the
// stored row held 123.46, and 0.0000001 was answered 201 with "amount":1e-07 while the
// stored row held 0.00: a create that reported success for money the ledger does not
// contain, and in the second case for an expense of nothing at all. Every total on the
// page is computed from the stored column, so the response and the ledger disagreed from
// the moment of the write with nothing to indicate it.
const maxAmountScale = 2

// amountScale reports how many digits follow the decimal point in v.
//
// strconv.FormatFloat with a precision of -1 produces the SHORTEST decimal string that
// parses back to exactly v, which is the only representation that answers the question the
// caller is really asking: "does this figure need more than two decimal places?" Formatting
// to a fixed precision could not distinguish 123.45 from 123.450000001, and inspecting the
// float arithmetically (v*100 == math.Trunc(v*100)) misreports ordinary two-decimal money
// because 123.45*100 is 12344.999999999998 in binary floating point. The 'f' format never
// emits an exponent, so a value as small as 1e-07 is rendered "0.0000001" and counted as
// the seven decimals it is rather than being mistaken for none.
func amountScale(v float64) int {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}

// normalizeCategory folds a blank category onto the "General" bucket that every read path
// already displays for it.
//
// The column is nullable and the API accepted an empty string, so three storage states -
// NULL, "" and "General" - all meant "general overhead". The ledger table renders all
// three as "General", but the expense report GROUPed on the raw column, so an empty string
// formed its own nameless bucket: the report gained an unlabelled row and the General row
// lost that expense's amount, which made two figures the operator reads side by side
// disagree with no visible cause. Collapsing the state on the way IN is what stops the
// divergence being recreated after the report's own grouping is corrected; a value that is
// blank only because of surrounding whitespace is treated the same way, since it would
// print as an empty chip exactly like "".
func normalizeCategory(category string) string {
	if strings.TrimSpace(category) == "" {
		return "General"
	}
	return category
}

// validExpenseFields reports the first caller error in a write body, or "" when the body
// is storable. Every check mirrors a constraint the database would otherwise enforce by
// aborting the statement, so applying them here is what keeps a malformed request in the
// 4xx range where the caller can act on it.
func validExpenseFields(e *models.Expense) string {
	if math.IsNaN(e.Amount) || math.IsInf(e.Amount, 0) {
		return "Invalid amount"
	}
	if e.Amount < -maxAmount || e.Amount > maxAmount {
		return "Amount out of range"
	}
	// Refuse a figure the column cannot hold exactly rather than storing a rounded one and
	// reporting the original back. Rejecting is the right answer for money: the caller
	// submitted a specific amount, and quietly recording a different one is a data-integrity
	// fault that no later read can detect. This also removes the degenerate case where a
	// positive amount rounded away to nothing - with at most two decimals, any value that
	// passes the "greater than zero" rule the write handlers apply is at least 0.01, so a
	// stored 0.00 can no longer be created from a non-zero request. The page's own amount
	// input already carries step="0.01", so no interaction it permits is affected.
	if amountScale(e.Amount) > maxAmountScale {
		return "Amount must have at most 2 decimal places"
	}
	if !validText(e.Category, maxCategoryLen) {
		return "Invalid category"
	}
	if !validText(e.Description, maxTextLen) {
		return "Invalid description"
	}
	if e.CarID != nil && !uuidPattern.MatchString(*e.CarID) {
		return "Invalid car_id"
	}
	if e.ClientID != nil && !uuidPattern.MatchString(*e.ClientID) {
		return "Invalid client_id"
	}
	return ""
}

func CreateExpenseAPI(c *fiber.Ctx) error {
	expense := new(models.Expense)
	if err := c.BodyParser(expense); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// A create carrying no date used to be given the server's current time. The date of an
	// expense is a fact about the transaction, not about when the request happened to arrive,
	// and substituting one for the other invented a value the caller never supplied: a body
	// with "date" omitted entirely, and one with "date":null, were both answered 201 and
	// filed against today. The row then sorts and reports under the wrong day - the ledger
	// orders by date and the expense report groups by it - and nothing in the response says
	// the date was not the one intended, because the substituted value is echoed back as
	// though it had been sent. A missing date is a caller error; time.Time's zero value is
	// what BodyParser leaves for both the absent key and an explicit null, so one check
	// covers both. An empty or ill-formed date string never reaches here: encoding/json
	// fails to unmarshal it into time.Time and BodyParser answers 400 above.
	if expense.Date.IsZero() {
		return c.Status(400).JSON(fiber.Map{"error": "Date is required"})
	}

	// Fold a blank category onto the General bucket that every read path already shows for
	// it, so this endpoint cannot introduce the empty-string state that split the expense
	// report into a labelled General row and an unnamed one.
	expense.Category = normalizeCategory(expense.Category)

	// An expense records money leaving the business, so zero and negative figures describe
	// nothing this ledger can hold. They were accepted without comment and rendered as "Ush 0"
	// and "Ush -500" rows, quietly distorting every total computed from the table. Reject them
	// as the caller error they are, with the same 400 shape this handler already uses.
	if expense.Amount <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "Amount must be greater than zero"})
	}

	// Reject a body the database would refuse before it reaches the database, so an
	// out-of-range amount, a NUL byte or a malformed foreign key is answered as the caller
	// error it is. Each of these previously produced an unlogged HTTP 500.
	if msg := validExpenseFields(expense); msg != "" {
		return c.Status(400).JSON(fiber.Map{"error": msg})
	}

	if err := database.CreateExpense(config.GetDB(), expense); err != nil {
		// A foreign key naming a vehicle or client that does not exist is also a caller
		// error; it is only detectable here, from the driver's own class code.
		if isForeignKeyViolation(err) {
			return c.Status(400).JSON(fiber.Map{"error": "Unknown car_id or client_id"})
		}
		// A failed create was otherwise silent on both sides: the caller got a generic
		// message and the log got nothing but Fiber's access line, which is exactly the
		// blindness that made the reported /expenses failure impossible to diagnose.
		// Record the driver error with the request context; the generic 500 body stays
		// exactly as it was.
		log.Printf("[EXPENSES] CreateExpense failed (category=%q amount=%v): %q", expense.Category, expense.Amount, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to create expense"})
	}

	// Answer with the stored record read back through the same joined projection the list and
	// detail endpoints use, rather than with the request body plus the two columns the INSERT
	// returned. The request body carries no car_plate or client_name - those live on cars and
	// clients and are resolved by a join - so a create naming a vehicle came back with
	// "car_id" populated and "car_plate":"", and a client with "client_name":"". A client that
	// renders the create response directly therefore showed a relation-less row until it
	// re-fetched the list, where the same record suddenly gained its plate. Re-reading makes
	// the 201 body identical to what GET /api/expenses/:id returns for the same row, so every
	// representation of the record agrees from the moment it exists.
	//
	// The write has already succeeded at this point, so a failed re-read must not be reported
	// as a failed create: log it and fall back to the record as inserted, which is exactly
	// what this endpoint used to return.
	created, err := database.GetExpenseByID(config.GetDB(), expense.ID)
	if err != nil {
		log.Printf("[EXPENSES] re-read after CreateExpense failed (id=%q): %q", expense.ID, err.Error())
		return c.Status(201).JSON(expense)
	}
	return c.Status(201).JSON(created)
}

func GetCarExpensesAPI(c *fiber.Ctx) error {
	carID := c.Params("car_id")
	// car_id is compared against a uuid column, so PostgreSQL aborts the statement with
	// "invalid input syntax for type uuid" (SQLSTATE 22P02) before it examines a single
	// row. This handler used to report that as HTTP 500 with nothing in the log at all -
	// the same "server broke for no visible reason" signature that made the reported
	// /expenses failure impossible to diagnose. Reject a malformed identifier as the
	// caller error it is, exactly as GetExpensesAPI rejects a malformed client_id, and
	// before any database round trip.
	if !uuidPattern.MatchString(carID) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid car_id"})
	}
	expenses, err := database.GetExpensesByCarID(config.GetDB(), carID)
	if err != nil {
		// Whatever is left here is a genuine server fault, so record the driver error
		// rather than discarding it. The client-facing body is unchanged.
		log.Printf("[EXPENSES] GetExpensesByCarID failed (car_id=%q): %q", carID, err.Error())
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
	// them bounds length. The length predicate counts runes, not bytes, so the bound
	// means the same thing here as the maxlength on the page's search box does.
	if utf8.RuneCountInString(search) > maxSearchLen || strings.ContainsRune(search, 0) || !utf8.ValidString(search) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid search"})
	}

	expenses, total, err := database.GetAllExpenses(config.GetDB(), search, clientID, limit, offset)
	if err != nil {
		// Log the underlying driver error before collapsing it into a generic 500.
		// The original code discarded err, which is why this failure was only ever
		// observable as a browser console message and never appeared in the logs.
		log.Printf("[EXPENSES] GetAllExpenses failed (search=%q client_id=%q limit=%d offset=%d): %q", search, clientID, limit, offset, err.Error())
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
	// Reject a malformed identifier before it reaches a uuid comparison (SQLSTATE 22P02).
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid expense id"})
	}
	expense, err := database.GetExpenseByID(config.GetDB(), id)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			// Only a missing row is a 404; a driver or connection failure is a server fault
			// and must leave a trace rather than being reported as "not found".
			log.Printf("[EXPENSES] GetExpenseByID failed (id=%q): %q", id, err.Error())
			return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch expense"})
		}
		return c.Status(404).JSON(fiber.Map{"error": "Expense not found"})
	}
	return c.JSON(expense)
}

func UpdateExpenseAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	// The id is compared against a uuid column, so a malformed one aborts the statement
	// with "invalid input syntax for type uuid" (SQLSTATE 22P02) - a caller error this
	// handler used to answer with HTTP 500. Reject it the way GetExpensesAPI already
	// rejects a malformed client_id, before any database round trip.
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	var data map[string]interface{}
	if err := c.BodyParser(&data); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// A PUT here replaces the whole record: database.UpdateExpense writes date, amount,
	// category, description, car_id and client_id unconditionally, so a field the body
	// OMITS is not left alone - it is overwritten with Go's zero value. A body of {}
	// therefore answered 200 while rewriting the stored row to a year-1 date, a zero
	// amount and empty text, destroying data on a success response. The type checks
	// below close that hole only when a field is PRESENT but ill-typed; requiring the
	// four core fields closes the missing-key trigger, which corrupted identically.
	// car_id and client_id stay optional because omitting them is how a caller detaches
	// an expense from its vehicle or client, which is what the page's own form does: when
	// an expense is moved from a vehicle to a client it sends only the new relation and
	// expects the other to be dropped.
	for _, field := range []string{"date", "amount", "category", "description"} {
		if _, ok := data[field]; !ok {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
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
		// Accept both the bare 2006-01-02 form and a full timestamp, which is what the
		// expenses page sends. Anything shorter than the date form cannot be a date.
		if !isString || len(dateStr) < 10 {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		// Parse the WHOLE value as an instant first, and only fall back to the date-only
		// form when it is not one.
		//
		// This used to read time.Parse("2006-01-02", dateStr[:10]): the string was cut to
		// its first ten characters and everything after the day was discarded, so an
		// update always stored midnight. The create path does not - BodyParser decodes
		// the same field straight into time.Time, which honours the full RFC 3339 value -
		// so POSTing 2026-08-16T13:45:30Z stored 13:45:30 while PUTting the identical
		// value stored 00:00:00. Editing any record therefore moved its timestamp
		// backwards to midnight, silently, on a 200 response: a row created at noon and
		// then edited for an unrelated field lost its time of day. The column is
		// TIMESTAMP WITH TIME ZONE and holds the instant, so the two endpoints now agree
		// on what the caller sent, and a caller that only knows the day can still send
		// the bare date form.
		//
		// A parse failure must not fall through: database.UpdateExpense writes
		// expense.Date unconditionally, so leaving it at Go's zero value silently
		// overwrote the stored row with a year-1 timestamp and still answered 200.
		parsed, perr := time.Parse(time.RFC3339, dateStr)
		if perr != nil {
			parsed, perr = time.Parse("2006-01-02", dateStr)
			if perr != nil {
				return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
			}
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
		// Same bound as CreateExpenseAPI: an edit must not be able to write an amount the
		// create path refuses.
		if value <= 0 {
			return c.Status(400).JSON(fiber.Map{"error": "Amount must be greater than zero"})
		}
		expense.Amount = value
	}
	if cat, ok := data["category"]; ok {
		value, isString := cat.(string)
		if !isString {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		// Same folding as the create path: a blank category becomes the General bucket
		// every read path already displays for it. An edit is the one way a stored empty
		// string could still be written after the create path stopped accepting one - the
		// page's category control holds that value for a record that already carries it -
		// and leaving it writable would keep recreating the state that split the expense
		// report into a labelled General row and an unnamed one. Nothing the operator sees
		// changes: the ledger chip, the delete confirmation and the report all render this
		// record as General both before and after the save.
		expense.Category = normalizeCategory(value)
	}
	if desc, ok := data["description"]; ok {
		value, isString := desc.(string)
		if !isString {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		expense.Description = value
	}
	// A relation is accepted as a string or as JSON null (the page omits the key entirely
	// when there is none). Any other type is a caller error: it used to be discarded in
	// silence, so a body carrying {"car_id":42} cleared the relation and still answered 200,
	// which reads to the caller as though the value had been applied. Both foreign keys also
	// carry the same 22P02 exposure as the path id above, so a malformed identifier is
	// rejected here rather than at the uuid column. An empty string keeps its established
	// meaning of "no link" and is left to the nil pointer.
	if carID, ok := data["car_id"]; ok && carID != nil {
		cid, isString := carID.(string)
		if !isString {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		if cid != "" {
			if !uuidPattern.MatchString(cid) {
				return c.Status(400).JSON(fiber.Map{"error": "Invalid car_id"})
			}
			expense.CarID = &cid
		}
	}
	if clientID, ok := data["client_id"]; ok && clientID != nil {
		cid, isString := clientID.(string)
		if !isString {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
		}
		if cid != "" {
			if !uuidPattern.MatchString(cid) {
				return c.Status(400).JSON(fiber.Map{"error": "Invalid client_id"})
			}
			expense.ClientID = &cid
		}
	}

	// The same storability checks the create path applies: an out-of-range amount, a NUL
	// byte or a malformed relation identifier is refused here rather than aborting the
	// statement in PostgreSQL and surfacing as HTTP 500.
	if msg := validExpenseFields(expense); msg != "" {
		return c.Status(400).JSON(fiber.Map{"error": msg})
	}

	if err := database.UpdateExpense(config.GetDB(), id, expense); err != nil {
		// A foreign key naming a vehicle or client that does not exist is a caller error and
		// deserves a body that says so. Everything else is classified by writeFailure: a row
		// that matched nothing -> 404, unacceptable data (SQLSTATE class 22/23) -> 400, and a
		// genuine fault -> one logged line plus the unchanged generic 500.
		if isForeignKeyViolation(err) {
			return c.Status(400).JSON(fiber.Map{"error": "Unknown car_id or client_id"})
		}
		return writeFailure(c, "UpdateExpense", id, err, "Failed to update expense")
	}
	return c.JSON(fiber.Map{"message": "Expense updated successfully"})
}

func DeleteExpenseAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	// Same uuid guard as UpdateExpenseAPI: a malformed id is a caller error, not the
	// HTTP 500 this handler used to return for it.
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	if err := database.DeleteExpense(config.GetDB(), id); err != nil {
		// database.DeleteExpense reports an id that matched no row as sql.ErrNoRows, which is a
		// caller error rather than a server fault - a repeated request, or a row another tab
		// removed first. Answering 500 to it made a double-clicked delete confirmation look
		// broken: the first request removed the record and the second came back as a server
		// failure, and the second response is the one the page toasted - so a delete that had
		// succeeded was reported to the user as "Failed to delete". writeFailure maps that case
		// to 404, unacceptable data (SQLSTATE class 22/23) to 400, and logs anything else before
		// returning the unchanged generic 500.
		return writeFailure(c, "DeleteExpense", id, err, "Failed to delete expense")
	}
	return c.JSON(fiber.Map{"message": "Expense deleted successfully"})
}
