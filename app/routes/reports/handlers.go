package reports

import (
	"errors"
	"log"
	"mms/app/config"
	"mms/app/database"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
)

// dateBoundLayouts are the forms a report bound is accepted in, in the order they are tried.
//
// Two clients supply these parameters and they do not agree on a shape, so both are honoured:
// the reports page sends the bare calendar date its <input type="date"> controls hold, while
// the expenses ledger asks for month-to-date with a last-instant-of-today upper bound
// ("2026-08-16T23:59:59.999999") so that expenses carrying a time of day are inside the
// window. RFC 3339 is accepted as well, since it is what every other endpoint in this
// application takes and a caller has no reason to expect otherwise here. time.Parse accepts a
// fractional second after the seconds field even when the layout omits it, so the microsecond
// form the ledger sends matches the second layout below.
var dateBoundLayouts = []string{"2006-01-02", "2006-01-02T15:04:05", time.RFC3339}

// parseDateBound validates one bound and returns the instant it denotes.
//
// Parsing rather than pattern-matching is deliberate: it is what rejects a value that has the
// right shape but is not a date, such as 2026-13-45. An empty bound is not passed here at all
// - it means "unbounded", which is how both pages ask for an all-time report.
func parseDateBound(value string) (time.Time, bool) {
	for _, layout := range dateBoundLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Rejection reasons for a report range. They are ordinary errors rather than pre-written
// responses, and the message of each is the exact text the caller receives - every one of them
// is authored here, so nothing derived from the driver or the schema can reach a response body
// through this path.
//
// The first version of this helper returned `c.Status(400).JSON(...)` as its error value and
// the handlers tested it for nil. That does not work: fiber.Ctx.JSON returns nil when it
// succeeds, so the test never fired, the query ran anyway, and the trailing c.JSON(report)
// overwrote the error body while the 400 status remained - a malformed range answered 400
// carrying a complete, silently UNFILTERED report. A real error value makes the early return
// unmissable.
var (
	errInvalidFromDate = errors.New("Invalid from date")
	errInvalidToDate   = errors.New("Invalid to date")
	errInvertedRange   = errors.New("End date is before start date")
)

// reportRange reads and validates the from/to parameters shared by all three report endpoints.
// It returns the two raw values to hand to the repository, or a non-nil error naming the reason
// the caller's range cannot be honoured.
//
// The three handlers used to pass these straight through. Every report interpolates them into
// a comparison against a timestamp column, so PostgreSQL rejected anything that is not a date
// with "invalid input syntax for type timestamp with time zone" (SQLSTATE 22007) before a
// single row was read: ?from=nope&to=also-nope produced three generic HTTP 500s, one per
// report, with nothing in the log. It is a caller error, and it is answered here now.
//
// An inverted range is refused for a different reason. It is not a database error - it
// executes and returns nothing - and returning an empty report for it is the misleading part:
// the page painted "Ush 0" and "0 sales" for a period that was never asked about, which reads
// as a fact about the business rather than as a malformed request. The reports page already
// refuses to Apply an inverted range; rejecting it here closes the same hole for every other
// way of reaching the endpoint, including the report cards that bypass Apply entirely.
func reportRange(c *fiber.Ctx) (string, string, error) {
	from := c.Query("from", "")
	to := c.Query("to", "")

	var fromTime, toTime time.Time
	if from != "" {
		parsed, ok := parseDateBound(from)
		if !ok {
			return "", "", errInvalidFromDate
		}
		fromTime = parsed
	}
	if to != "" {
		parsed, ok := parseDateBound(to)
		if !ok {
			return "", "", errInvalidToDate
		}
		toTime = parsed
	}
	// Compared by calendar day, not by instant, because the upper bound is inclusive of its
	// whole day: the repository turns `to` into "< to + 1 day". Comparing the instants would
	// reject from=2026-08-16T10:00:00 with to=2026-08-16, a same-day range that is perfectly
	// answerable.
	if from != "" && to != "" && fromTime.Truncate(24*time.Hour).After(toTime.Truncate(24*time.Hour)) {
		return "", "", errInvertedRange
	}

	return from, to, nil
}

// reportFailure records a genuine server fault and answers with the unchanged generic body.
// The three handlers discarded err entirely, so a failing report left no trace anywhere - the
// same blindness that made the original /expenses failure impossible to diagnose. The driver
// text is escaped with %q so a caller-controlled bound that reached the message cannot inject
// a newline and forge a second log line.
func reportFailure(c *fiber.Ctx, op, from, to string, err error, message string) error {
	log.Printf("[REPORTS] %s failed (from=%s to=%s): %q", op, strconv.Quote(from), strconv.Quote(to), err.Error())
	return c.Status(500).JSON(fiber.Map{"error": message})
}

func ShowReports(c *fiber.Ctx) error {
	user := c.Locals("user")
	return c.Render("reports", fiber.Map{
		"Title":       "Analytics & Reports",
		"CurrentPage": "reports",
		"User":        user,
	})
}

func GetSalesReportAPI(c *fiber.Ctx) error {
	from, to, rangeErr := reportRange(c)
	if rangeErr != nil {
		return c.Status(400).JSON(fiber.Map{"error": rangeErr.Error()})
	}
	report, err := database.GetSalesReport(config.GetDB(), from, to)
	if err != nil {
		return reportFailure(c, "GetSalesReport", from, to, err, "Failed to fetch sales report")
	}
	return c.JSON(report)
}

func GetExpenseReportAPI(c *fiber.Ctx) error {
	from, to, rangeErr := reportRange(c)
	if rangeErr != nil {
		return c.Status(400).JSON(fiber.Map{"error": rangeErr.Error()})
	}
	report, err := database.GetExpenseReport(config.GetDB(), from, to)
	if err != nil {
		return reportFailure(c, "GetExpenseReport", from, to, err, "Failed to fetch expense report")
	}
	return c.JSON(report)
}

// GetFleetReportAPI keeps its name, its route key and its JSON payload keys exactly as they
// are: the reports page requests it as /api/reports/fleet and reads total_cars, sold_cars and
// the rest by name, so renaming any of them would break the vehicle report. Only the words the
// user reads were changed to "Vehicles", and those live in the templates.
func GetFleetReportAPI(c *fiber.Ctx) error {
	from, to, rangeErr := reportRange(c)
	if rangeErr != nil {
		return c.Status(400).JSON(fiber.Map{"error": rangeErr.Error()})
	}
	report, err := database.GetFleetReport(config.GetDB(), from, to)
	if err != nil {
		return reportFailure(c, "GetFleetReport", from, to, err, "Failed to fetch fleet report")
	}
	return c.JSON(report)
}
