package database

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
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

// Sentinel errors describing the three ways a payment can be the CALLER's fault rather than
// a server fault. RecordDebtPayment used to report all of them with fmt.Errorf, and the HTTP
// handler had no way to tell them apart from a driver failure, so it answered HTTP 500 with
// the error text in the body: an overpayment was reported as though the server had broken,
// and the response leaked internal wording. Returning identifiable errors lets the handler
// map each one to the status it deserves while keeping its message curated.
var (
	ErrDebtNotFound          = errors.New("debt not found")
	ErrPaymentNotPositive    = errors.New("payment amount must be greater than zero")
	ErrPaymentExceedsBalance = errors.New("payment amount exceeds the remaining balance")
)

// centsPerUnit is the scale of the money columns: numeric(15,2) holds two decimal places, so
// one currency unit is one hundred cents.
const centsPerUnit = 100

// toCents converts a currency figure to whole cents, rounding to the nearest cent.
//
// This is the same rounding PostgreSQL applies when it stores a value into numeric(15,2), so
// the integer this returns is exactly what the column holds. Rounding rather than truncating
// matters: a balance of 0.07 arrives from the driver as 0.070000000000000006 and a balance of
// 8.20 as 8.199999999999999, so truncating 8.199999999999999*100 would yield 819 cents and
// lose a cent from a figure the database considers exact. The largest value the column can
// hold is 9999999999999.99, i.e. 999999999999999 cents, which is three orders of magnitude
// inside int64's range, so no overflow is reachable.
func toCents(v float64) int64 {
	return int64(math.Round(v * centsPerUnit))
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
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDebtNotFound
		}
		return err
	}

	// Settle in whole cents rather than in floating-point currency.
	//
	// remaining_balance is numeric(15,2) and is scanned into a float64, so a decimal figure
	// that binary floating point cannot represent exactly - which includes most amounts
	// ending in anything but .00, .25, .50 or .75 - arrives with a tiny error attached. Two
	// consequences followed from doing the arithmetic in that form:
	//
	//   - `newBalance == 0` is an exact comparison against a value that accumulates error
	//     across successive payments. Paying a 0.30 balance as 0.10 then 0.20 leaves
	//     -2.8e-17, not 0, so the receivable was left in "partial" while the column - which
	//     rounds to two places - stored 0.00. The row then read as fully paid everywhere the
	//     balance is displayed, while every status comparison still treated it as
	//     outstanding: it kept its debtor count, kept appearing in the overdue selection and
	//     could never be closed, because no payment above zero was still accepted.
	//   - `paymentAmount > currentBalance` could reject the exact settling payment for the
	//     same reason, which is how a fractional balance became impossible to clear.
	//
	// Converting both sides to int64 cents once removes the error entirely: the comparison,
	// the subtraction and the zero test are all exact, and the value written back is derived
	// from the cent total rather than from an accumulating float.
	balanceCents := toCents(currentBalance)
	paymentCents := toCents(paymentAmount)

	if paymentCents <= 0 {
		return ErrPaymentNotPositive
	}
	if paymentCents > balanceCents {
		return fmt.Errorf("%w: payment %.2f exceeds balance %.2f", ErrPaymentExceedsBalance, paymentAmount, currentBalance)
	}

	newBalanceCents := balanceCents - paymentCents
	newBalance := float64(newBalanceCents) / centsPerUnit
	newStatus := "partial"
	if newBalanceCents == 0 {
		newStatus = "paid"
	}
	// Record the transaction for the cent-exact amount actually applied to the balance, so
	// the payment history always sums to the difference the receivable moved by.
	paymentAmount = float64(paymentCents) / centsPerUnit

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
