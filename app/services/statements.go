package services

import (
	"bytes"
	"database/sql"
	"fmt"
	"html/template"
	"log"
	"math"
	"mms/app/database"
	"time"
)

// StatementDebt holds a single debt's info for the statement template.
type StatementDebt struct {
	CarMake           string
	CarModel          string
	CarNumberPlate    string
	AmountFormatted   string
	DaysOverdue       int
	DueDateFormatted  string
}

// SendOverdueStatements fetches all overdue debts grouped by client,
// generates a PDF statement for each client with a valid email, and sends it.
// Returns a summary message.
func SendOverdueStatements(db *sql.DB) (string, error) {
	grouped, err := database.GetOverdueDebtsGroupedByClient(db)
	if err != nil {
		return "", fmt.Errorf("failed to fetch overdue debts: %w", err)
	}

	if len(grouped) == 0 {
		return "No overdue debts found. All receivables are current.", nil
	}

	sentCount := 0
	totalClients := 0
	var errors []string

	for clientID, debts := range grouped {
		if len(debts) == 0 {
			continue
		}

		client := debts[0] // All debts share the same client info
		if client.ClientEmail == "" {
			log.Printf("[STATEMENT] Skipping client %q (%s) — no email address", client.ClientName, clientID)
			continue
		}

		totalClients++

		// Build debt list for template
		type tmplData struct {
			ClientName    string
			ClientPhone   string
			ClientEmail   string
			ClientAddress string
			Debts         []StatementDebt
			DebtCount     int
			TotalFormatted  string
			StatementDate string
			GeneratedDate string
		}

		var totalAmount float64
		var stDebts []StatementDebt
		for _, d := range debts {
			totalAmount += d.RemainingBalance
			dueDateFormatted := d.PaymentDeadline.Format("Jan 2, 2006")
			stDebts = append(stDebts, StatementDebt{
				CarMake:          d.CarMake,
				CarModel:         d.CarModel,
				CarNumberPlate:   d.CarNumberPlate,
				AmountFormatted:  formatNumStatement(d.RemainingBalance),
				DaysOverdue:      d.DaysOverdue,
				DueDateFormatted: dueDateFormatted,
			})
		}

		// Prepare data
		data := tmplData{
			ClientName:    client.ClientName,
			ClientPhone:   client.ClientPhone,
			ClientEmail:   client.ClientEmail,
			ClientAddress: client.ClientAddress,
			Debts:         stDebts,
			DebtCount:     len(stDebts),
			TotalFormatted:  formatNumStatement(totalAmount),
			StatementDate: time.Now().Format("January 2, 2006"),
			GeneratedDate: time.Now().Format("January 2, 2006 15:04 MST"),
		}

		// Render HTML
		htmlContent, err := renderStatementHTML(data)
		if err != nil {
			errors = append(errors, fmt.Sprintf("%s: render error — %v", client.ClientName, err))
			continue
		}

		// Generate PDF
		pdfData, err := GeneratePDFFromHTML(htmlContent)
		if err != nil {
			errors = append(errors, fmt.Sprintf("%s: PDF error — %v", client.ClientName, err))
			continue
		}

		// Send email
		subject := fmt.Sprintf("Overdue Payment Statement — MMS Motors")
		emailBody := fmt.Sprintf(`<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"><style>
body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif; background: #f1f5f9; padding: 24px; }
.container { max-width: 560px; margin: 0 auto; background: #ffffff; border-radius: 12px; overflow: hidden; box-shadow: 0 1px 3px rgba(0,0,0,0.08); }
.header { background: linear-gradient(135deg, #dc2626, #b91c1c); padding: 28px 32px; text-align: center; }
.header h1 { color: #ffffff; font-size: 20px; font-weight: 800; margin: 0; text-transform: uppercase; }
.header h1 span { color: #fca5a5; }
.header p { color: #fca5a5; font-size: 10px; text-transform: uppercase; letter-spacing: 2px; margin: 4px 0 0; }
.body { padding: 28px 32px; }
.body h2 { font-size: 16px; font-weight: 700; color: #0f172a; margin: 0 0 12px; }
.body p { font-size: 13px; color: #475569; line-height: 1.7; margin: 0 0 16px; }
.summary { background: #fef2f2; border: 1px solid #fecaca; border-radius: 8px; padding: 16px; margin-bottom: 20px; }
.summary .row { display: flex; justify-content: space-between; padding: 6px 0; border-bottom: 1px solid #fee2e2; font-size: 12px; }
.summary .row:last-child { border-bottom: none; }
.summary .label { color: #991b1b; font-weight: 600; text-transform: uppercase; font-size: 10px; letter-spacing: 0.5px; }
.summary .value { color: #dc2626; font-weight: 700; }
.footer { padding: 20px 32px; text-align: center; font-size: 10px; color: #94a3b8; border-top: 1px solid #e2e8f0; text-transform: uppercase; letter-spacing: 1px; }
</style></head>
<body>
<div class="container">
<div class="header"><h1>MMS <span>Motors</span></h1><p>Overdue Statement Attached</p></div>
<div class="body">
<h2>Dear %s,</h2>
<p>Please find attached your overdue payment statement. You have <strong>%d overdue debt(s)</strong> totalling <strong>Ush %s</strong>.</p>
<div class="summary">
<div class="row"><span class="label">Client</span><span class="value">%s</span></div>
<div class="row"><span class="label">Overdue Debts</span><span class="value">%d</span></div>
<div class="row"><span class="label">Total Owed</span><span class="value">Ush %s</span></div>
</div>
<p>Please arrange payment as soon as possible. If you have any questions or need to discuss a payment plan, contact our collections team.</p>
</div>
<div class="footer">MMS Motors &middot; Motor Management System</div>
</div>
</body>
</html>`,
			client.ClientName,
			len(stDebts),
			formatNumStatement(totalAmount),
			client.ClientName,
			len(stDebts),
			formatNumStatement(totalAmount),
		)

		attachmentName := fmt.Sprintf("Overdue_Statement_%s.pdf", safeFileName(client.ClientName))
		if err := SendEmailWithAttachment(client.ClientEmail, subject, emailBody, attachmentName, pdfData); err != nil {
			errors = append(errors, fmt.Sprintf("%s: email error — %v", client.ClientName, err))
			continue
		}

		log.Printf("[STATEMENT] Sent overdue statement to %s (%s) — %d debts, Ush %s",
			client.ClientName, client.ClientEmail, len(stDebts), formatNumStatement(totalAmount))
		sentCount++
	}

	if sentCount == 0 && len(errors) == 0 {
		return "No overdue debts with client email addresses found.", nil
	}

	result := fmt.Sprintf("Sent %d overdue statement(s) via email to %d client(s).", sentCount, totalClients)
	if len(errors) > 0 {
		result += fmt.Sprintf(" %d error(s): %s", len(errors), errors[0])
		if len(errors) > 1 {
			result += fmt.Sprintf(" (and %d more)", len(errors)-1)
		}
	}
	return result, nil
}

// renderStatementHTML renders the statement template to HTML string.
func renderStatementHTML(data interface{}) (string, error) {
	tmpl := template.New("statement.html").Funcs(template.FuncMap{
		"addInt": func(a, b int) int { return a + b },
	})

	tmpl, err := tmpl.ParseFiles("./app/templates/debts/statement.html")
	if err != nil {
		return "", fmt.Errorf("failed to parse statement template: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("failed to execute statement template: %w", err)
	}

	return buf.String(), nil
}

// formatNumStatement formats a float64 with thousand separators, stating cents when the amount has
// any.
//
// This truncated to int(n), so a statement sent to a client UNDERSTATED what was owed: a balance
// of 12,500,000.50 was billed as "12,500,000", and the same truncation could drop a whole unit
// when a numeric(15,2) value arrived from the driver as 8.9999999999. Amounts owed in a document
// a client is asked to pay against have to be exact. Whole amounts are unaffected.
func formatNumStatement(n float64) string {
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

// safeFileName replaces spaces and special characters for filename safety.
func safeFileName(name string) string {
	result := ""
	for _, c := range name {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			result += string(c)
		} else if c == ' ' {
			result += "_"
		}
	}
	if result == "" {
		return "client"
	}
	return result
}
