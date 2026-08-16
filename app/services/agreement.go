package services

import (
	"bytes"
	"database/sql"
	"fmt"
	"html/template"
	"math"
	"mms/app/database"
	"mms/app/models"
	"time"
)

// RenderAgreementHTML renders the sale agreement template to an HTML string.
func RenderAgreementHTML(db *sql.DB, carID string) (string, error) {
	data, err := database.GetSaleAgreementData(db, carID)
	if err != nil {
		return "", fmt.Errorf("failed to fetch agreement data: %w", err)
	}

	car, ok := data["car"].(*models.Car)
	if !ok || car == nil {
		return "", fmt.Errorf("car not found")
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

	// Extract installments
	rawInstallments := []map[string]interface{}{}
	if instList, ok := data["installments"]; ok && instList != nil {
		if insts, ok := instList.([]map[string]interface{}); ok {
			rawInstallments = insts
		}
	}

	// This function renders the SAME template as the on-screen agreement
	// (app/routes/cars/handlers.go ShowAgreement), so it has to supply the same fields and the
	// same figures. It previously supplied neither: the struct carried no Outstanding field, so
	// the emailed and PDF copies failed to render outright once the schedule gained its
	// outstanding column, and the amounts it did supply were the wrong ones. Keeping the two
	// paths congruent is what stops the printed and emailed copies of one contract disagreeing.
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
		// "scheduled" is the instalment as agreed; "outstanding" is what is still owed on it.
		// This read "amount" - the live remaining balance - so the emailed schedule shrank every
		// time a payment was recorded and a fully paid sale mailed out a schedule of zeros.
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

		dueDateStr := "\u2014"
		if dl, ok := inst["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			dueDateStr = dl.Format("January 2, 2006")
		}

		status := ""
		if st, ok := inst["status"].(string); ok {
			status = st
		}

		formattedInstallments = append(formattedInstallments, FormattedInstallment{
			Amount:      formatNumAgreement(scheduled),
			Outstanding: formatNumAgreement(outstanding),
			DueDate:     dueDateStr,
			Status:      status,
		})
	}

	// The agreed sale price, not the derived landed valuation. See the equivalent comment in
	// ShowAgreement: car.Price is purchase plus expenses, so mailing it to the buyer put the
	// business's own cost basis on the contract in place of the buyer's obligation.
	price := car.SalePrice
	if price <= 0 {
		price = car.Price
	}
	balance := price - downPayment

	deadlineStr := ""
	if len(rawInstallments) > 0 {
		if dl, ok := rawInstallments[len(rawInstallments)-1]["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			deadlineStr = dl.Format("January 2, 2006")
		}
	}

	// The date of the SALE, not of the printout - this used time.Now(), so a contract emailed or
	// re-generated months after the fact claimed the sale happened that day. GeneratedDate below
	// still records when the document was produced.
	saleDate := car.UpdatedAt
	if sd, ok := data["sale_date"].(time.Time); ok && !sd.IsZero() {
		saleDate = sd
	}

	// Whether the schedule adds up to the financed balance, compared in whole cents for the same
	// reason as in ShowAgreement: both sides originate in numeric(15,2) columns read into
	// float64, so an exact comparison would trip over representation error, not a real gap.
	installmentsReconcile := len(formattedInstallments) == 0 ||
		int64(math.Round(totalInstallments*100)) == int64(math.Round(balance*100))

	// Parse and execute the agreement template
	tmpl := template.New("agreement.html").Funcs(template.FuncMap{
		"addInt": func(a, b int) int { return a + b },
	})

	tmpl, err = tmpl.ParseFiles("./app/templates/cars/agreement.html")
	if err != nil {
		return "", fmt.Errorf("failed to parse agreement template: %w", err)
	}

	var buf bytes.Buffer
	err = tmpl.Execute(&buf, map[string]interface{}{
		"Car":                        car,
		"BuyerName":                  buyerName,
		"BuyerPhone":                 buyerPhone,
		"BuyerEmail":                 buyerEmail,
		"BuyerAddress":               buyerAddress,
		"SellerName":                 sellerName,
		"SellerPhone":                sellerPhone,
		"SalePriceFormatted":         formatNumAgreement(price),
		"LandedValuationFormatted":   formatNumAgreement(car.Price),
		"DownPaymentFormatted":       formatNumAgreement(downPayment),
		"BalanceFormatted":           formatNumAgreement(balance),
		"TotalInstallmentsFormatted": formatNumAgreement(totalInstallments),
		"TotalOutstandingFormatted":  formatNumAgreement(totalOutstanding),
		"InstallmentsReconcile":      installmentsReconcile,
		"HasInstallments":            len(formattedInstallments) > 0,
		"PaymentDeadline":            deadlineStr,
		"SaleDate":                   saleDate.Format("January 2, 2006"),
		"GeneratedDate":              time.Now().Format("January 2, 2006 15:04 MST"),
		"Installments":               formattedInstallments,
	})
	if err != nil {
		return "", fmt.Errorf("failed to execute agreement template: %w", err)
	}

	return buf.String(), nil
}

// SendAgreementEmail generates a PDF of the sale agreement and emails it to the buyer.
func SendAgreementEmail(db *sql.DB, carID string) error {
	// Get car and buyer email
	car, err := database.GetCarByID(db, carID)
	if err != nil {
		return fmt.Errorf("car not found: %w", err)
	}

	// Get buyer email
	if car.ClientID == nil {
		return fmt.Errorf("car has no buyer assigned")
	}
	buyer, err := database.GetClientByID(db, *car.ClientID)
	if err != nil {
		return fmt.Errorf("buyer not found: %w", err)
	}
	if buyer.Email == "" {
		return fmt.Errorf("buyer has no email address")
	}

	// Render agreement HTML
	htmlContent, err := RenderAgreementHTML(db, carID)
	if err != nil {
		return fmt.Errorf("failed to render agreement: %w", err)
	}

	// Generate PDF
	pdfData, err := GeneratePDFFromHTML(htmlContent)
	if err != nil {
		return fmt.Errorf("failed to generate PDF: %w", err)
	}

	// Send email with PDF attachment
	subject := fmt.Sprintf("Sale Agreement - %s %s (%s)", car.Make, car.Model, car.NumberPlate)
	emailBody := fmt.Sprintf(`<!DOCTYPE html>
<html>
<head>
	<meta charset="UTF-8">
	<style>
		body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif; background: #f1f5f9; padding: 24px; }
		.container { max-width: 560px; margin: 0 auto; background: #ffffff; border-radius: 12px; overflow: hidden; box-shadow: 0 1px 3px rgba(0,0,0,0.08); }
		.header { background: linear-gradient(135deg, #1e293b, #334155); padding: 28px 32px; text-align: center; }
		.header h1 { color: #ffffff; font-size: 20px; font-weight: 800; margin: 0; text-transform: uppercase; letter-spacing: -0.5px; }
		.header h1 span { color: #818cf8; }
		.header p { color: #94a3b8; font-size: 10px; text-transform: uppercase; letter-spacing: 2px; margin: 4px 0 0; }
		.body { padding: 28px 32px; }
		.body h2 { font-size: 16px; font-weight: 700; color: #0f172a; margin: 0 0 12px; }
		.body p { font-size: 13px; color: #475569; line-height: 1.7; margin: 0 0 16px; }
		.details { background: #f8fafc; border: 1px solid #e2e8f0; border-radius: 8px; padding: 16px; margin-bottom: 20px; }
		.details .row { display: flex; justify-content: space-between; padding: 6px 0; border-bottom: 1px solid #f1f5f9; font-size: 12px; }
		.details .row:last-child { border-bottom: none; }
		.details .label { color: #94a3b8; font-weight: 600; text-transform: uppercase; font-size: 10px; letter-spacing: 0.5px; }
		.details .value { color: #0f172a; font-weight: 700; }
		.btn { display: inline-block; background: #6366f1; color: #ffffff; text-decoration: none; padding: 12px 28px; border-radius: 8px; font-size: 13px; font-weight: 700; }
		.footer { padding: 20px 32px; text-align: center; font-size: 10px; color: #94a3b8; border-top: 1px solid #e2e8f0; text-transform: uppercase; letter-spacing: 1px; }
	</style>
</head>
<body>
	<div class="container">
		<div class="header">
			<h1>MMS <span>Motors</span></h1>
			<p>Sale Agreement Attached</p>
		</div>
		<div class="body">
			<h2>Hello %s,</h2>
			<p>Please find attached the sale agreement for <strong>%s %s</strong> (Plate: <strong>%s</strong>).</p>
			<div class="details">
				<div class="row"><span class="label">Vehicle</span><span class="value">%s %s (%d)</span></div>
				<div class="row"><span class="label">Plate Number</span><span class="value">%s</span></div>
				<div class="row"><span class="label">Sale Price</span><span class="value">UGX %s</span></div>
			</div>
			<p style="text-align:center;margin-bottom:0;"><a href="%s" class="btn">View Agreement Online</a></p>
		</div>
		<div class="footer">MMS Motors &middot; Motor Management System</div>
	</div>
</body>
</html>`,
		buyer.Name,
		car.Make, car.Model, car.NumberPlate,
		car.Make, car.Model, car.Year,
		car.NumberPlate,
		// The agreed sale price. This summary line quoted car.Price, the derived landed
		// valuation, so the covering e-mail stated a different price from the agreement
		// attached to it - and disclosed the business's cost basis to the buyer.
		formatNumAgreement(agreementSalePrice(car)),
		fmt.Sprintf("http://localhost:8082/cars/%s/agreement", carID),
	)

	attachmentName := fmt.Sprintf("Sale_Agreement_%s.pdf", car.NumberPlate)
	return SendEmailWithAttachment(buyer.Email, subject, emailBody, attachmentName, pdfData)
}

// agreementSalePrice is the price a sale was agreed at: the stored sale price, falling back to
// the derived landed valuation only when no sale price was recorded, so historical records can
// never render as "0".
func agreementSalePrice(car *models.Car) float64 {
	if car.SalePrice > 0 {
		return car.SalePrice
	}
	return car.Price
}

// formatNumAgreement formats an amount with thousand separators, stating cents when the amount
// has any.
//
// This truncated to int(n), which on a contract is not a rounding preference but a misstatement:
// a vehicle sold for 85,000,000.50 had its price printed, e-mailed and signed as "85,000,000",
// and an instalment schedule of 32,500,000.13 + 32,500,000.12 printed as two rows of
// "32,500,000" that appeared not to add up to the balance financed. Truncation could also lose a
// whole unit outright, because a numeric(15,2) value read into float64 can arrive as
// 8.9999999999, which int() renders as 8. Whole amounts - the overwhelming majority - are
// unaffected and still print without a decimal part.
func formatNumAgreement(n float64) string {
	if n == 0 {
		return "0"
	}
	return formatMoneyExact(n)
}

// formatMoneyExact renders an amount in whole cents with thousand separators, appending the cents
// only when they are non-zero. Rounding is applied on the cent value rather than truncating, so
// float representation error cannot shift the figure.
func formatMoneyExact(n float64) string {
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
