package database

import (
	"database/sql"
	"fmt"
	"time"
)

// DebtReminder represents a debt with client and car details for sending reminders.
type DebtReminder struct {
	DebtID          string
	ClientID        string
	ClientName      string
	ClientEmail     string
	CarMake         string
	CarModel        string
	CarNumberPlate  string
	RemainingBalance float64
	PaymentDeadline time.Time
	NextPaymentDate time.Time
	ReminderType    string // "upcoming" or "overdue"
	Status          string
}

// GetDebtsDueForReminder fetches debts that need email reminders.
// upcoming: next_payment_date is within the next `upcomingDays` days and no reminder sent in cooldown period
// overdue: payment_deadline has passed, status != 'paid', and no overdue reminder sent in cooldown period
func GetDebtsDueForReminder(db *sql.DB, upcomingDays int, cooldownHours int) ([]DebtReminder, error) {
	now := time.Now()
	cooldownDuration := time.Duration(-cooldownHours) * time.Hour

	query := `
		SELECT 
			d.id AS debt_id,
			d.client_id,
			-- The reminder and statement paths read the same nullable columns the ledger does:
			-- clients.email and cars.number_plate are both nullable in the schema, and both are
			-- scanned into plain string fields below. A single row with either one NULL aborted
			-- rows.Scan with "converting NULL to string is unsupported" and failed the WHOLE
			-- operation - one client without an email address was enough to stop every overdue
			-- statement in the run from being sent. COALESCE them at the SQL boundary, which is
			-- the same treatment the expense, client and vehicle reads already use.
			c.name AS client_name,
			COALESCE(c.email, '') AS client_email,
			cr.make AS car_make,
			cr.model AS car_model,
			COALESCE(cr.number_plate, '') AS car_number_plate,
			d.remaining_balance,
			d.payment_deadline,
			d.next_payment_date,
			d.status
		FROM debts d
		JOIN clients c ON d.client_id = c.id
		JOIN cars cr ON d.car_id = cr.id
		WHERE d.status NOT IN ('paid')
		AND c.email IS NOT NULL AND c.email != ''
		AND (
			-- Upcoming: next_payment_date is within upcomingDays
			(d.next_payment_date IS NOT NULL
			 AND d.next_payment_date >= $1
			 AND d.next_payment_date <= $2
			 AND (d.last_reminder_sent_at IS NULL OR d.last_reminder_sent_at < $3))
			OR
			-- Overdue: payment_deadline has passed
			(d.payment_deadline IS NOT NULL
			 AND d.payment_deadline < $1
			 AND (d.last_overdue_reminder_sent_at IS NULL OR d.last_overdue_reminder_sent_at < $3))
		)
		ORDER BY d.next_payment_date ASC
	`

	upcomingThreshold := now.AddDate(0, 0, upcomingDays)
	cooldownThreshold := now.Add(cooldownDuration)

	rows, err := db.Query(query, now, upcomingThreshold, cooldownThreshold)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var reminders []DebtReminder
	for rows.Next() {
		var r DebtReminder
		var paymentDeadline, nextPaymentDate sql.NullTime

		err := rows.Scan(
			&r.DebtID,
			&r.ClientID,
			&r.ClientName,
			&r.ClientEmail,
			&r.CarMake,
			&r.CarModel,
			&r.CarNumberPlate,
			&r.RemainingBalance,
			&paymentDeadline,
			&nextPaymentDate,
			&r.Status,
		)
		if err != nil {
			return nil, err
		}

		if paymentDeadline.Valid {
			r.PaymentDeadline = paymentDeadline.Time
		}
		if nextPaymentDate.Valid {
			r.NextPaymentDate = nextPaymentDate.Time
		}

		// Determine reminder type
		if paymentDeadline.Valid && paymentDeadline.Time.Before(now) {
			r.ReminderType = "overdue"
		} else {
			r.ReminderType = "upcoming"
		}

		reminders = append(reminders, r)
	}

	return reminders, nil
}

// GetDebtForReminder fetches a single debt with client and car details for sending a manual reminder.
func GetDebtForReminder(db *sql.DB, debtID string) (*DebtReminder, error) {
	query := `
		SELECT 
			d.id AS debt_id,
			d.client_id,
			c.name AS client_name,
			-- Same NULL exposure as the batch query above; this one feeds the single manual
			-- reminder, where a NULL plate on the vehicle failed the request outright.
			COALESCE(c.email, '') AS client_email,
			cr.make AS car_make,
			cr.model AS car_model,
			COALESCE(cr.number_plate, '') AS car_number_plate,
			d.remaining_balance,
			d.payment_deadline,
			d.next_payment_date,
			d.status
		FROM debts d
		JOIN clients c ON d.client_id = c.id
		JOIN cars cr ON d.car_id = cr.id
		WHERE d.id = $1
	`

	var r DebtReminder
	var clientEmail sql.NullString
	var paymentDeadline, nextPaymentDate sql.NullTime

	err := db.QueryRow(query, debtID).Scan(
		&r.DebtID,
		&r.ClientID,
		&r.ClientName,
		&clientEmail,
		&r.CarMake,
		&r.CarModel,
		&r.CarNumberPlate,
		&r.RemainingBalance,
		&paymentDeadline,
		&nextPaymentDate,
		&r.Status,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("debt not found")
		}
		return nil, err
	}

	if clientEmail.Valid {
		r.ClientEmail = clientEmail.String
	}
	if paymentDeadline.Valid {
		r.PaymentDeadline = paymentDeadline.Time
	}
	if nextPaymentDate.Valid {
		r.NextPaymentDate = nextPaymentDate.Time
	}

	// Determine reminder type based on deadline
	now := time.Now()
	if paymentDeadline.Valid && paymentDeadline.Time.Before(now) {
		r.ReminderType = "overdue"
	} else {
		r.ReminderType = "upcoming"
	}

	return &r, nil
}

// OverdueDebtInfo holds debt + client + car details for generating overdue statements.
type OverdueDebtInfo struct {
	DebtID           string
	ClientID         string
	ClientName       string
	ClientEmail      string
	ClientPhone      string
	ClientAddress    string
	CarMake          string
	CarModel         string
	CarNumberPlate   string
	RemainingBalance float64
	PaymentDeadline  time.Time
	DaysOverdue      int
}

// GetOverdueDebtsGroupedByClient fetches all overdue debts grouped by client.
// Returns a map of clientID -> slice of debts (with client info on each debt).
func GetOverdueDebtsGroupedByClient(db *sql.DB) (map[string][]OverdueDebtInfo, error) {
	now := time.Now()

	query := `
		SELECT 
			d.id AS debt_id,
			d.client_id,
			c.name AS client_name,
			-- This is the projection that broke the "Send Overdue Statements" action: a single
			-- overdue client with no email address aborted the scan and the endpoint answered
			-- HTTP 500, so no statement went out for anyone. phone and address were already
			-- read through sql.NullString; email and the plate were not.
			COALESCE(c.email, '') AS client_email,
			c.phone AS client_phone,
			c.address AS client_address,
			cr.make AS car_make,
			cr.model AS car_model,
			COALESCE(cr.number_plate, '') AS car_number_plate,
			d.remaining_balance,
			d.payment_deadline
		FROM debts d
		JOIN clients c ON d.client_id = c.id
		JOIN cars cr ON d.car_id = cr.id
		WHERE d.status NOT IN ('paid')
		AND d.payment_deadline IS NOT NULL
		AND d.payment_deadline < $1
		ORDER BY c.name ASC, d.payment_deadline ASC
	`

	rows, err := db.Query(query, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	grouped := make(map[string][]OverdueDebtInfo)
	for rows.Next() {
		var info OverdueDebtInfo
		var clientPhone, clientAddress sql.NullString
		paymentDeadline := time.Time{}

		err := rows.Scan(
			&info.DebtID,
			&info.ClientID,
			&info.ClientName,
			&info.ClientEmail,
			&clientPhone,
			&clientAddress,
			&info.CarMake,
			&info.CarModel,
			&info.CarNumberPlate,
			&info.RemainingBalance,
			&paymentDeadline,
		)
		if err != nil {
			return nil, err
		}

		info.PaymentDeadline = paymentDeadline
		info.DaysOverdue = int(now.Sub(paymentDeadline).Hours() / 24)
		if info.DaysOverdue < 0 {
			info.DaysOverdue = 0
		}

		if clientPhone.Valid {
			info.ClientPhone = clientPhone.String
		}
		if clientAddress.Valid {
			info.ClientAddress = clientAddress.String
		}

		grouped[info.ClientID] = append(grouped[info.ClientID], info)
	}

	return grouped, nil
}

// MarkDebtReminderSent updates the last_reminder_sent_at and reminder_count for a debt.
func MarkDebtReminderSent(db *sql.DB, debtID string, reminderType string) error {
	if reminderType == "overdue" {
		_, err := db.Exec(`
			UPDATE debts 
			SET last_reminder_sent_at = NOW(), 
			    last_overdue_reminder_sent_at = NOW(),
			    reminder_count = COALESCE(reminder_count, 0) + 1, 
			    updated_at = NOW() 
			WHERE id = $1`, debtID)
		return err
	}

	_, err := db.Exec(`
		UPDATE debts 
		SET last_reminder_sent_at = NOW(), 
		    reminder_count = COALESCE(reminder_count, 0) + 1, 
		    updated_at = NOW() 
		WHERE id = $1`, debtID)
	return err
}
