package database

import (
	"database/sql"
	"fmt"
	"mms/app/models"
	"time"
)

func CreateDebt(db *sql.DB, debt *models.Debt) error {
	query := `INSERT INTO debts (client_id, car_id, remaining_balance, payment_deadline, next_payment_date, status, updated_at)
			  VALUES ($1, $2, $3, $4, $5, $6, NOW())
			  RETURNING id, created_at, updated_at`

	return db.QueryRow(query, debt.ClientID, debt.CarID, debt.RemainingBalance, debt.PaymentDeadline, debt.NextPaymentDate, debt.Status).Scan(
		&debt.ID, &debt.CreatedAt, &debt.UpdatedAt,
	)
}

func GetDebts(db *sql.DB, search string, clientID string, limit, offset int) ([]interface{}, int, error) {
	var total int
	var args []interface{}
	var whereClause string
	var countWhere string

	searchQuery := "%" + search + "%"

	if search != "" && clientID != "" {
		whereClause = `WHERE d.client_id = $1 AND (c.name ILIKE $2 OR cr.number_plate ILIKE $2)`
		countWhere = `WHERE d.client_id = $1 AND (c.name ILIKE $2 OR cr.number_plate ILIKE $2)`
		args = []interface{}{clientID, searchQuery}
	} else if clientID != "" {
		whereClause = `WHERE d.client_id = $1`
		countWhere = `WHERE d.client_id = $1`
		args = []interface{}{clientID}
	} else if search != "" {
		whereClause = `WHERE c.name ILIKE $1 OR cr.number_plate ILIKE $1`
		countWhere = `WHERE c.name ILIKE $1 OR cr.number_plate ILIKE $1`
		args = []interface{}{searchQuery}
	} else {
		whereClause = ""
		countWhere = ""
	}

	countQuery := `SELECT COUNT(*) FROM debts d
				   JOIN clients c ON d.client_id = c.id
				   JOIN cars cr ON d.car_id = cr.id ` + countWhere
	err := db.QueryRow(countQuery, args...).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	argIdx := len(args)
	query := fmt.Sprintf(`SELECT d.id, d.client_id, d.car_id, d.remaining_balance, d.payment_deadline, d.next_payment_date, d.status, d.created_at, d.updated_at,
			  c.name as client_name, c.phone as client_phone, c.email as client_email, cr.number_plate as car_number_plate,
			  (SELECT COUNT(*) FROM debts d2 WHERE d2.car_id = d.car_id AND d2.client_id = d.client_id) as plan_total,
			  (SELECT COUNT(*) FROM debts d2 WHERE d2.car_id = d.car_id AND d2.client_id = d.client_id AND d2.created_at <= d.created_at) as plan_index
			  FROM debts d
			  JOIN clients c ON d.client_id = c.id
			  JOIN cars cr ON d.car_id = cr.id
			  %s ORDER BY d.next_payment_date ASC LIMIT $%d OFFSET $%d`, whereClause, argIdx+1, argIdx+2)

	queryArgs := append(args, limit, offset)
	rows, err := db.Query(query, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var debts []interface{}
	for rows.Next() {
		var d models.Debt
		var clientName, clientPhone, clientEmail sql.NullString
		var carPlate string
		var planTotal, planIndex int
		if err := rows.Scan(&d.ID, &d.ClientID, &d.CarID, &d.RemainingBalance, &d.PaymentDeadline, &d.NextPaymentDate, &d.Status, &d.CreatedAt, &d.UpdatedAt, &clientName, &clientPhone, &clientEmail, &carPlate, &planTotal, &planIndex); err != nil {
			return nil, 0, err
		}

		clientEmailStr := ""
		if clientEmail.Valid {
			clientEmailStr = clientEmail.String
		}

		debtMap := map[string]interface{}{
			"id":                d.ID,
			"client_id":         d.ClientID,
			"car_id":            d.CarID,
			"remaining_balance": d.RemainingBalance,
			"payment_deadline":  d.PaymentDeadline,
			"next_payment_date": d.NextPaymentDate,
			"status":            d.Status,
			"created_at":        d.CreatedAt,
			"updated_at":        d.UpdatedAt,
			"client_name":       clientName.String,
			"client_phone":      clientPhone.String,
			"client_email":      clientEmailStr,
			"car_number_plate":  carPlate,
			"plan_total":        planTotal,
			"plan_index":        planIndex,
		}
		debts = append(debts, debtMap)
	}
	return debts, total, nil
}

func UpdateDebt(db *sql.DB, id string, debt *models.Debt) error {
	query := `UPDATE debts SET client_id=$1, car_id=$2, remaining_balance=$3, payment_deadline=$4, next_payment_date=$5, status=$6, updated_at=NOW() WHERE id=$7`
	result, err := db.Exec(query, debt.ClientID, debt.CarID, debt.RemainingBalance, debt.PaymentDeadline, debt.NextPaymentDate, debt.Status, id)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func DeleteDebt(db *sql.DB, id string) error {
	result, err := db.Exec(`DELETE FROM debts WHERE id=$1`, id)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func RecordDebtPayment(db *sql.DB, debtID string, paymentAmount float64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Get current remaining balance
	var currentBalance float64
	var carID, clientID sql.NullString
	err = tx.QueryRow(`SELECT remaining_balance, car_id, client_id FROM debts WHERE id = $1 FOR UPDATE`, debtID).
		Scan(&currentBalance, &carID, &clientID)
	if err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("debt not found")
		}
		return err
	}

	if paymentAmount <= 0 {
		return fmt.Errorf("payment amount must be greater than 0")
	}
	if paymentAmount > currentBalance {
		return fmt.Errorf("payment amount (%.2f) exceeds remaining balance (%.2f)", paymentAmount, currentBalance)
	}

	newBalance := currentBalance - paymentAmount
	newStatus := "partial"
	if newBalance == 0 {
		newStatus = "paid"
	}

	// 2. Update debt balance & status
	_, err = tx.Exec(`UPDATE debts SET remaining_balance = $1, status = $2, updated_at = NOW() WHERE id = $3`,
		newBalance, newStatus, debtID)
	if err != nil {
		return err
	}

	// 3. Record income transaction linked to this debt
	var carIDPtr, clientIDPtr *string
	if carID.Valid {
		carIDPtr = &carID.String
	}
	if clientID.Valid {
		clientIDPtr = &clientID.String
	}

	var txnID string
	var txnCreatedAt time.Time
	txnQuery := `INSERT INTO transactions (type, car_id, client_id, debt_id, amount, date)
				  VALUES ('income', $1, $2, $3, $4, NOW())
				  RETURNING id, created_at`
	if err := tx.QueryRow(txnQuery, carIDPtr, clientIDPtr, debtID, paymentAmount).Scan(&txnID, &txnCreatedAt); err != nil {
		return err
	}

	return tx.Commit()
}

func GetDebtPayments(db *sql.DB, debtID string) ([]map[string]interface{}, error) {
	query := `SELECT id, amount, date, created_at
			  FROM transactions
			  WHERE debt_id = $1
			  ORDER BY date DESC`

	rows, err := db.Query(query, debtID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var payments []map[string]interface{}
	for rows.Next() {
		var id string
		var amount float64
		var date, createdAt time.Time
		if err := rows.Scan(&id, &amount, &date, &createdAt); err != nil {
			return nil, err
		}
		payments = append(payments, map[string]interface{}{
			"id":         id,
			"amount":     amount,
			"date":       date,
			"created_at": createdAt,
		})
	}
	return payments, nil
}
