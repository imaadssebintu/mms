package services

import (
	"errors"
	"fmt"
	"log"
	"mms/app/config"
	"mms/app/database"
	"time"
)

// ErrClientHasNoEmail reports that a reminder cannot be sent because the client record
// carries no email address. It is the only caller-visible outcome on the manual-reminder
// path that is not a driver or SMTP failure, so it is identifiable and the HTTP handler
// reports it as a request problem with this wording rather than as a server fault.
var ErrClientHasNoEmail = errors.New("client has no email address")

// Default reminder config values used when no user preferences are set
type ReminderConfig struct {
	UpcomingDays    int           `json:"upcoming_days"`
	CooldownHours   int           `json:"cooldown_hours"`
	CheckInterval   time.Duration `json:"-"`
	CheckIntervalMins int         `json:"check_interval_mins"`
	EmailAlerts     bool          `json:"email_alerts"`
}

func defaultReminderConfig() ReminderConfig {
	return ReminderConfig{
		UpcomingDays:       3,
		CooldownHours:      24,
		CheckIntervalMins:  60,
		CheckInterval:      1 * time.Hour,
		EmailAlerts:        true,
	}
}

func loadReminderConfig() ReminderConfig {
	cfg := defaultReminderConfig()

	db := config.GetDB()
	if db == nil {
		return cfg
	}

	// Fetch preferences from the first user (single-tenant)
	prefs, err := database.GetFirstUserPreferences(db)
	if err != nil {
		return cfg
	}

	// Read reminder config from preferences
	if reminderRaw, ok := prefs["reminder_config"]; ok {
		if reminderMap, ok := reminderRaw.(map[string]interface{}); ok {
			if v, ok := reminderMap["upcoming_days"]; ok {
				if f, ok := v.(float64); ok && f > 0 {
					cfg.UpcomingDays = int(f)
				}
			}
			if v, ok := reminderMap["cooldown_hours"]; ok {
				if f, ok := v.(float64); ok && f > 0 {
					cfg.CooldownHours = int(f)
				}
			}
			if v, ok := reminderMap["check_interval_mins"]; ok {
				if f, ok := v.(float64); ok && f > 0 {
					cfg.CheckIntervalMins = int(f)
					cfg.CheckInterval = time.Duration(cfg.CheckIntervalMins) * time.Minute
				}
			}
			if v, ok := reminderMap["email_alerts"]; ok {
				if b, ok := v.(bool); ok {
					cfg.EmailAlerts = b
				}
			}
		}
	}

	return cfg
}

// StartDebtReminderScheduler starts a background goroutine that periodically
// checks for debts needing reminders and sends email notifications.
func StartDebtReminderScheduler() {
	go func() {
		// Run once immediately on startup
		processDebtReminders()

		// Then re-read config and run on a ticker
		cfg := loadReminderConfig()
		ticker := time.NewTicker(cfg.CheckInterval)
		defer ticker.Stop()

		for range ticker.C {
			processDebtReminders()
		}
	}()

	log.Println("[REMINDER] Debt reminder scheduler started")
}

// SendManualDebtReminder sends a reminder email for a specific debt immediately.
// Returns a user-friendly message describing what was sent.
func SendManualDebtReminder(debtID string) (string, error) {
	db := config.GetDB()
	if db == nil {
		return "", fmt.Errorf("database not available")
	}

	reminder, err := database.GetDebtForReminder(db, debtID)
	if err != nil {
		return "", fmt.Errorf("failed to fetch debt: %w", err)
	}

	if reminder.ClientEmail == "" {
		// Identifiable, because this is the one failure on this path that is neither a server
		// fault nor a driver error: the receivable is fine and the request was well formed,
		// the client record simply has no address to send to. The HTTP handler answers it in
		// the 4xx range with this exact wording, which is actionable and discloses nothing;
		// every other failure here wraps a driver or SMTP error and must stay generic.
		return "", ErrClientHasNoEmail
	}

	companyName := getCompanyName()

	if err := sendDebtReminderEmail(*reminder, companyName); err != nil {
		return "", fmt.Errorf("failed to send email: %w", err)
	}

	// Mark as sent
	if err := database.MarkDebtReminderSent(db, reminder.DebtID, reminder.ReminderType); err != nil {
		log.Printf("[REMINDER] Failed to mark reminder sent for debt %s: %v", reminder.DebtID, err)
	}

	reminderTypeStr := "upcoming payment"
	if reminder.ReminderType == "overdue" {
		reminderTypeStr = "overdue"
	}

	return fmt.Sprintf("%s reminder sent to %s (%s)", reminderTypeStr, reminder.ClientName, reminder.ClientEmail), nil
}

func GetReminderConfig() ReminderConfig {
	return loadReminderConfig()
}

func UpdateReminderConfig(cfg ReminderConfig) error {
	db := config.GetDB()
	if db == nil {
		return fmt.Errorf("database not available")
	}

	// Get existing preferences from first user
	prefs, err := database.GetUserPreferences(db, "")
	if err != nil {
		prefs = make(map[string]interface{})
	}

	prefs["reminder_config"] = map[string]interface{}{
		"upcoming_days":       cfg.UpcomingDays,
		"cooldown_hours":      cfg.CooldownHours,
		"check_interval_mins": cfg.CheckIntervalMins,
		"email_alerts":        cfg.EmailAlerts,
	}

	return database.UpdateFirstUserPreferences(db, prefs)
}

func processDebtReminders() {
	cfg := loadReminderConfig()

	if !cfg.EmailAlerts {
		log.Println("[REMINDER] Email alerts disabled in preferences, skipping reminder check")
		return
	}

	db := config.GetDB()
	if db == nil {
		log.Println("[REMINDER] Database not available, skipping reminder check")
		return
	}

	reminders, err := database.GetDebtsDueForReminder(db, cfg.UpcomingDays, cfg.CooldownHours)
	if err != nil {
		log.Printf("[REMINDER] Failed to fetch debts due for reminder: %v", err)
		return
	}

	if len(reminders) == 0 {
		log.Println("[REMINDER] No debts due for reminder at this time")
		return
	}

	log.Printf("[REMINDER] Found %d debt(s) due for reminder", len(reminders))

	companyName := getCompanyName()

	for _, r := range reminders {
		if err := sendDebtReminderEmail(r, companyName); err != nil {
			log.Printf("[REMINDER] Failed to send reminder for debt %s: %v", r.DebtID, err)
			continue
		}

		// Mark as sent
		if err := database.MarkDebtReminderSent(db, r.DebtID, r.ReminderType); err != nil {
			log.Printf("[REMINDER] Failed to mark reminder sent for debt %s: %v", r.DebtID, err)
		}
	}
}

func getCompanyName() string {
	db := config.GetDB()
	if db == nil {
		return "MMS Motors"
	}

	var companyName string
	err := db.QueryRow("SELECT COALESCE(company_name, 'MMS Motors') FROM users LIMIT 1").Scan(&companyName)
	if err != nil {
		return "MMS Motors"
	}
	if companyName == "" {
		return "MMS Motors"
	}
	return companyName
}

func sendDebtReminderEmail(r database.DebtReminder, companyName string) error {
	templatePath := "app/templates/emails/debt-reminder.html"

	carInfo := fmt.Sprintf("%s %s", r.CarMake, r.CarModel)
	formattedAmount := formatCurrencyWithCommas(r.RemainingBalance)

	var title, message, badgeText string
	var headerColor, headerColorEnd, badgeBg, badgeTextColor, amountColor string

	if r.ReminderType == "overdue" {
		title = "⚠️ Payment Overdue"
		message = fmt.Sprintf("This is a reminder that your payment for <strong>%s</strong> is now <strong>overdue</strong>. Please arrange payment at your earliest convenience to avoid any further escalation.",
			carInfo)
		badgeText = "OVERDUE"
		headerColor = "#dc2626"
		headerColorEnd = "#ef4444"
		badgeBg = "#fef2f2"
		badgeTextColor = "#dc2626"
		amountColor = "#dc2626"
	} else {
		title = "📅 Upcoming Payment Reminder"
		message = fmt.Sprintf("This is a friendly reminder that your next payment for <strong>%s</strong> is due soon. Please ensure timely payment to keep your account in good standing.",
			carInfo)
		badgeText = "UPCOMING"
		headerColor = "#6366f1"
		headerColorEnd = "#a855f7"
		badgeBg = "#eef2ff"
		badgeTextColor = "#4f46e5"
		amountColor = "#0f172a"
	}

	paymentDeadline := r.PaymentDeadline.Format("Jan 02, 2006")
	nextPaymentDate := r.NextPaymentDate.Format("Jan 02, 2006")

	if r.PaymentDeadline.IsZero() {
		paymentDeadline = "Not set"
	}
	if r.NextPaymentDate.IsZero() {
		nextPaymentDate = "Not set"
	}

	data := map[string]string{
		"CompanyName":     companyName,
		"Title":           title,
		"ClientName":      r.ClientName,
		"Message":         message,
		"BadgeText":       badgeText,
		"FormattedAmount": formattedAmount,
		"CarInfo":         carInfo,
		"NumberPlate":     r.CarNumberPlate,
		"PaymentDeadline": paymentDeadline,
		"NextPaymentDate": nextPaymentDate,
		"HeaderColor":     headerColor,
		"HeaderColorEnd":  headerColorEnd,
		"BadgeBg":         badgeBg,
		"BadgeTextColor":  badgeTextColor,
		"AmountColor":     amountColor,
	}

	subject := fmt.Sprintf("[%s] %s - %s", companyName, title, carInfo)

	return SendTemplatedEmail(r.ClientEmail, subject, templatePath, data)
}
