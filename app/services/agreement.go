package services

import (
	"bytes"
	"database/sql"
	"fmt"
	"html/template"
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

	type FormattedInstallment struct {
		Amount  string
		DueDate string
	}
	var formattedInstallments []FormattedInstallment
	var totalInstallments float64
	for _, inst := range rawInstallments {
		amt := 0.0
		if a, ok := inst["amount"].(float64); ok {
			amt = a
		}
		totalInstallments += amt

		dueDateStr := "\u2014"
		if dl, ok := inst["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			dueDateStr = dl.Format("January 2, 2006")
		}

		formattedInstallments = append(formattedInstallments, FormattedInstallment{
			Amount:  formatNumAgreement(amt),
			DueDate: dueDateStr,
		})
	}

	price := car.Price
	balance := price - downPayment

	deadlineStr := ""
	if len(rawInstallments) > 0 {
		if dl, ok := rawInstallments[len(rawInstallments)-1]["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			deadlineStr = dl.Format("January 2, 2006")
		}
	}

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
		"DownPaymentFormatted":       formatNumAgreement(downPayment),
		"BalanceFormatted":           formatNumAgreement(balance),
		"TotalInstallmentsFormatted": formatNumAgreement(totalInstallments),
		"PaymentDeadline":            deadlineStr,
		"SaleDate":                   time.Now().Format("January 2, 2006"),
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
		formatNumAgreement(car.Price),
		fmt.Sprintf("http://localhost:8000/cars/%s/agreement", carID),
	)

	attachmentName := fmt.Sprintf("Sale_Agreement_%s.pdf", car.NumberPlate)
	return SendEmailWithAttachment(buyer.Email, subject, emailBody, attachmentName, pdfData)
}

func formatNumAgreement(n float64) string {
	if n == 0 {
		return "0"
	}
	intPart := int(n)
	s := fmt.Sprintf("%d", intPart)
	result := ""
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			result += ","
		}
		result += string(c)
	}
	return result
}
