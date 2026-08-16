package cars

import (
	"fmt"
	"math"
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"time"

	"github.com/gofiber/fiber/v2"
)

func ShowCars(c *fiber.Ctx) error {
	user := c.Locals("user")
	return c.Render("cars", fiber.Map{
		"Title":       "Vehicles",
		"CurrentPage": "cars",
		"User":        user,
	})
}

func ShowAgreement(c *fiber.Ctx) error {
	carID := c.Params("id")
	user := c.Locals("user")

	data, err := database.GetSaleAgreementData(config.GetDB(), carID)
	if err != nil {
		return c.Status(404).Render("cars", fiber.Map{
			"Title":       "Vehicles",
			"CurrentPage": "cars",
			"User":        user,
			"Error":       "Sale not found",
		})
	}

	car, ok := data["car"].(*models.Car)
	if !ok || car == nil {
		return c.Status(404).Render("cars", fiber.Map{
			"Title":       "Vehicles",
			"CurrentPage": "cars",
			"User":        user,
			"Error":       "Car not found",
		})
	}

	// Extract buyer info
	var buyerName, buyerPhone, buyerEmail, buyerAddress string
	if b, ok := data["buyer"]; ok && b != nil {
		if buyer, ok := b.(*models.Client); ok {
			buyerName = buyer.Name
			buyerPhone = buyer.Phone
			buyerEmail = buyer.Email
			buyerAddress = buyer.Address
		}
	}

	// Extract seller info
	var sellerName, sellerPhone string
	if s, ok := data["seller"]; ok && s != nil {
		if seller, ok := s.(*models.Client); ok {
			sellerName = seller.Name
			sellerPhone = seller.Phone
		}
	}

	downPayment := 0.0
	if dp, ok := data["down_payment"].(float64); ok {
		downPayment = dp
	}

	// Extract & pre-format installments for the template
	rawInstallments := []map[string]interface{}{}
	if instList, ok := data["installments"]; ok && instList != nil {
		if insts, ok := instList.([]map[string]interface{}); ok {
			rawInstallments = insts
		}
	}

	// Build pre-formatted installments for the template.
	//
	// Amount is the SCHEDULED figure - what the instalment was agreed at - so the table states
	// the schedule the buyer signed rather than what happens to be left on it today. Outstanding
	// is carried alongside it so the document can also show progress against that schedule
	// without the two being confused. Previously only the live remaining balance was available
	// and it was printed as the schedule, so the contract's own figures stopped adding up as
	// soon as a payment was recorded.
	type FormattedInstallment struct {
		Amount      string
		Outstanding string
		DueDate     string
		Status      string
	}
	var formattedInstallments []FormattedInstallment
	var totalInstallments float64
	var totalOutstanding float64
	for _, inst := range rawInstallments {
		scheduled := 0.0
		if a, ok := inst["scheduled"].(float64); ok {
			scheduled = a
		}
		outstanding := 0.0
		if a, ok := inst["outstanding"].(float64); ok {
			outstanding = a
		}
		totalInstallments += scheduled
		totalOutstanding += outstanding

		dueDateStr := "—"
		if dl, ok := inst["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			dueDateStr = dl.Format("January 2, 2006")
		}

		status := ""
		if st, ok := inst["status"].(string); ok {
			status = st
		}

		formattedInstallments = append(formattedInstallments, FormattedInstallment{
			Amount:      formatNum(scheduled),
			Outstanding: formatNum(outstanding),
			DueDate:     dueDateStr,
			Status:      status,
		})
	}

	// The price this document states is the price the sale was AGREED at, which is the stored
	// sale price - not car.Price, which is the derived landed valuation (purchase plus expenses).
	// Printing the valuation here put the business's cost basis on a contract in the place
	// reserved for the buyer's obligation: for one sold vehicle the stored sale price was
	// 285,000,000 while the agreement printed 240,000,000, and the sales report - which reads
	// the stored column - reported the first. A sold vehicle whose stored price is somehow zero
	// falls back to the previous behaviour rather than printing "Ush 0", so no existing record
	// can render worse than it did.
	price := car.SalePrice
	if price <= 0 {
		price = car.Price
	}
	balance := price - downPayment

	// Find overall payment deadline (last installment's deadline)
	deadlineStr := ""
	if len(rawInstallments) > 0 {
		if dl, ok := rawInstallments[len(rawInstallments)-1]["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			deadlineStr = dl.Format("January 2, 2006")
		}
	}

	// The agreement is a complete standalone document - it carries its own <html>, <head>,
	// <title> and print stylesheet - so it must NOT be wrapped in the application shell. The
	// layout has to be passed as Render's third argument; passing it as a "layout" key inside
	// the data map (as this call did) is just an unused template variable, so the app-wide
	// ViewsLayout ("layouts/main") applied anyway. That produced two <title> elements (the tab
	// read "Sale Agreement - MMS Motors - MMS Motors"), leaked the agreement's own body padding
	// onto the shell, printed the shell's opaque 224px sidebar and fixed header onto the legal
	// contract, and - because the shell's scrolling <main> clips its content - truncated the
	// printed contract to a single page, losing the terms, the signature block and every witness
	// block, leaving a contract that could not be signed. Rendering with the repository's empty
	// layout suppresses the global layout for this response only.
	// The date of the SALE, not the date of the printout. This read time.Now(), so a contract
	// reprinted months later stated that the sale happened that day - over signatures given on
	// the real date. The repository supplies the down-payment transaction's date, which is when
	// the sale was recorded; the vehicle's own last-modified timestamp is the fallback for a
	// sale with no such transaction. GeneratedDate below still says when the document was
	// produced, which is what that line is for.
	saleDate := car.UpdatedAt
	if sd, ok := data["sale_date"].(time.Time); ok && !sd.IsZero() {
		saleDate = sd
	}

	// Does the schedule add up to what was financed? The two are computed from different places
	// - the balance from the sale price and the down payment, the total from the instalment rows
	// - so they can legitimately disagree if a sale was recorded oddly, and a contract must not
	// quietly present figures that do not reconcile. Compared in whole cents because both sides
	// come from numeric(15,2) columns read into float64, where an exact comparison would trip
	// over the representation error rather than over a real discrepancy.
	installmentsReconcile := len(formattedInstallments) == 0 ||
		int64(math.Round(totalInstallments*100)) == int64(math.Round(balance*100))

	return c.Render("cars/agreement", fiber.Map{
		"Title":                      "Sale Agreement - MMS Motors",
		"CurrentPage":                "cars",
		"User":                       user,
		"Car":                        car,
		"BuyerName":                  buyerName,
		"BuyerPhone":                 buyerPhone,
		"BuyerEmail":                 buyerEmail,
		"BuyerAddress":               buyerAddress,
		"SellerName":                 sellerName,
		"SellerPhone":                sellerPhone,
		"SalePriceFormatted":         formatNum(price),
		"LandedValuationFormatted":   formatNum(car.Price),
		"DownPaymentFormatted":       formatNum(downPayment),
		"BalanceFormatted":           formatNum(balance),
		"TotalInstallmentsFormatted": formatNum(totalInstallments),
		"TotalOutstandingFormatted":  formatNum(totalOutstanding),
		"InstallmentsReconcile":      installmentsReconcile,
		"HasInstallments":            len(formattedInstallments) > 0,
		"PaymentDeadline":            deadlineStr,
		"SaleDate":                   saleDate.Format("January 2, 2006"),
		"GeneratedDate":              time.Now().Format("January 2, 2006 15:04 MST"),
		"Installments":               formattedInstallments,
	}, "layouts/empty")
}

// formatNum formats an amount for the sale agreement with thousand separators, stating cents when
// the amount has any.
//
// This truncated to int(n). On a contract that is a misstatement rather than a rounding choice: a
// vehicle sold for 85,000,000.50 had its price printed and signed as "85,000,000", and a schedule
// of 32,500,000.13 + 32,500,000.12 printed as two rows of "32,500,000" that looked as though they
// did not add up to the balance financed shown above them. Truncation could lose a whole unit as
// well, since a numeric(15,2) value read into float64 can arrive as 8.9999999999, which int()
// renders as 8. Whole amounts still print with no decimal part, so nothing that was already
// correct changes appearance.
func formatNum(n float64) string {
	if n == 0 {
		return "0"
	}
	cents := int64(math.Round(n * 100))
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	units := cents / 100
	frac := cents % 100

	s := fmt.Sprintf("%d", units)
	grouped := ""
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			grouped += ","
		}
		grouped += string(c)
	}
	if frac == 0 {
		return sign + grouped
	}
	return fmt.Sprintf("%s%s.%02d", sign, grouped, frac)
}
