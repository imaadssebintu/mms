package clients

import (
	"database/sql"
	"errors"
	"log"
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/lib/pq"
)

// uuidPattern matches the canonical 8-4-4-4-12 hexadecimal UUID form PostgreSQL's
// gen_random_uuid() produces. Path identifiers are checked against it before they reach a
// uuid-typed column, because PostgreSQL aborts the statement with "invalid input syntax for type
// uuid" (SQLSTATE 22P02) on malformed input — a caller error that was answered here as "Client
// not found", which is a different and misleading thing to tell a client.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Pagination bounds for the clients list. The default of 8 is what the directory page requests;
// the cap bounds the work one request can ask for. Both are applied to values that arrive from
// the query string, which is why they exist at all: strconv.Atoi returns 0 for unparseable input
// and accepts negatives, and page=0 or page=abc therefore produced a NEGATIVE offset, which
// PostgreSQL refuses outright with "OFFSET must not be negative" (SQLSTATE 2201X) — surfacing as
// HTTP 500 on a request that was simply malformed.
const (
	defaultClientLimit = 8
	maxClientLimit     = 100
	maxClientPage      = 1 << 20
)

// paginate reads and clamps the page/limit pair, returning the values to use.
//
// The upper bound on page is not cosmetic either: strconv.Atoi accepts the whole int64 range, so
// (page-1)*limit overflows and wraps to a negative offset, reproducing the very failure the lower
// clamp prevents. A page this far beyond the end returns no rows either way.
func paginate(c *fiber.Ctx) (page, limit, offset int) {
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 {
		page = 1
	}
	if page > maxClientPage {
		page = maxClientPage
	}
	limit, err = strconv.Atoi(c.Query("limit", strconv.Itoa(defaultClientLimit)))
	if err != nil || limit < 1 {
		limit = defaultClientLimit
	}
	if limit > maxClientLimit {
		limit = maxClientLimit
	}
	return page, limit, (page - 1) * limit
}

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

func GetClientsAPI(c *fiber.Ctx) error {
	search := c.Query("search", "")
	if !validSearch(search) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid search"})
	}
	page, limit, offset := paginate(c)

	clients, total, err := database.GetAllClients(config.GetDB(), search, limit, offset)
	if err != nil {
		// This failure was completely silent: the caller got a generic message and the server
		// log got nothing but Fiber's access line, so a client record holding a NULL column —
		// which is all it took to break this endpoint — was indistinguishable from a database
		// outage. The driver message is escaped rather than interpolated raw, because it can
		// quote a caller-supplied value back and a CR or LF inside one would split this single
		// event into several forged log lines.
		log.Printf("[CLIENTS] GetAllClients failed (search=%q limit=%d offset=%d): %q", search, limit, offset, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch clients"})
	}

	return c.JSON(fiber.Map{
		"clients":  clients,
		"total":    total,
		"has_more": total > page*limit,
	})
}

func GetClientAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	client, err := database.GetClientByID(config.GetDB(), id)
	if err != nil {
		// Only a missing row is a 404. Every error used to answer 404, so a client that DOES
		// exist but carries a NULL column reported itself as absent, and a genuine outage did
		// too — with nothing in the log either way.
		if errors.Is(err, sql.ErrNoRows) {
			return c.Status(404).JSON(fiber.Map{"error": "Client not found"})
		}
		log.Printf("[CLIENTS] GetClientByID failed (id=%q): %q", id, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to fetch client"})
	}
	return c.JSON(client)
}

func CreateClientAPI(c *fiber.Ctx) error {
	client := new(models.Client)
	if err := c.BodyParser(client); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if err := database.CreateClient(config.GetDB(), client); err != nil {
		return writeFailure(c, "CreateClient", "", err, "Failed to create client")
	}

	return c.Status(201).JSON(client)
}

func UpdateClientAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}
	client := new(models.Client)
	if err := c.BodyParser(client); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if err := database.UpdateClient(config.GetDB(), id, client); err != nil {
		return writeFailure(c, "UpdateClient", id, err, "Failed to update client")
	}

	// Fetch updated client
	updated, err := database.GetClientByID(config.GetDB(), id)
	if err != nil {
		log.Printf("[CLIENTS] GetClientByID after update failed (id=%q): %q", id, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Client updated but failed to fetch"})
	}

	return c.JSON(updated)
}

func DeleteClientAPI(c *fiber.Ctx) error {
	id := c.Params("id")
	if !uuidPattern.MatchString(id) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid id"})
	}

	// debts.client_id is declared ON DELETE CASCADE, so removing a client USED TO destroy that
	// client's receivables with it: a single DELETE removed the client and an active debt worth
	// real money, the confirmation said only "Are you sure? This cannot be undone", and nothing
	// anywhere recorded that a receivable had been written off. Money owed is not something an
	// application may discard as a side effect of tidying a contact list.
	//
	// The delete is therefore refused while receivables exist, and the response itemises exactly
	// what is in the way so the operator can settle or delete those debts first. A caller that
	// genuinely means to discard them can repeat the request with ?force=true, which is recorded
	// in the log as the deliberate act it is. Cars, expenses and transactions are ON DELETE SET
	// NULL — they survive the delete, detached — so they never block it; they are reported for
	// information only.
	dependents, err := database.CountClientDependents(config.GetDB(), id)
	if err != nil {
		log.Printf("[CLIENTS] CountClientDependents failed (id=%q): %q", id, err.Error())
		return c.Status(500).JSON(fiber.Map{"error": "Failed to delete client"})
	}

	force := c.Query("force") == "true"
	debtCount := dependents.ActiveDebts + dependents.SettledDebts

	if debtCount > 0 && !force {
		return c.Status(409).JSON(fiber.Map{
			"error":      "This client has receivables that would be deleted with them",
			"dependents": dependents,
		})
	}

	if debtCount > 0 {
		// An audit line for a deliberate destructive action, with the value being written off.
		log.Printf("[CLIENTS] forced delete of client %q removing %d debt(s) worth %.2f (active=%d settled=%d) requested by user %v",
			id, debtCount, dependents.OutstandingAmount, dependents.ActiveDebts, dependents.SettledDebts, c.Locals("user_email"))
	}

	if err := database.DeleteClient(config.GetDB(), id); err != nil {
		return writeFailure(c, "DeleteClient", id, err, "Failed to delete client")
	}

	return c.JSON(fiber.Map{
		"message":    "Client deleted successfully",
		"dependents": dependents,
	})
}

// writeFailure answers a failed client write with the status the failure actually deserves.
//
// Every one of these paths used to answer HTTP 500 for anything the repository handed back,
// which told an API client the server was broken when the request was at fault: a duplicate or
// over-long value, and an id that matches no row, are both caller errors. Only a genuine fault
// reaches the log, so a client sending bad data cannot fill it, and the driver's own text never
// reaches the caller.
func writeFailure(c *fiber.Ctx, op, id string, err error, message string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return c.Status(404).JSON(fiber.Map{"error": "Client not found"})
	}
	if class := sqlStateClass(err); class == "22" || class == "23" {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}
	log.Printf("[CLIENTS] %s failed (id=%q): %q", op, id, err.Error())
	return c.Status(500).JSON(fiber.Map{"error": message})
}

// sqlStateClass returns the two-character SQLSTATE class of a driver error, or "" when the error
// did not come from PostgreSQL. Class 22 is a data exception (a value too long, a bad numeric)
// and class 23 an integrity constraint violation (a duplicate, a foreign key pointing nowhere);
// both mean the submitted data was unacceptable rather than the server being broken. Only the
// class is inspected, so the driver's own wording never influences the response.
func sqlStateClass(err error) string {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return string(pqErr.Code.Class())
	}
	return ""
}
