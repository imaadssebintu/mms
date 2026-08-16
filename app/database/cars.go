package database

import (
	"database/sql"
	"fmt"
	"mms/app/models"
	"time"
)

func CreateCar(db *sql.DB, car *models.Car) error {
	query := `INSERT INTO cars (make, model, year, color, engine_number, chassis_number, price, purchase_price, sold, client_id, seller_id, number_plate, updated_at)
			  VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW())
			  RETURNING id, created_at, updated_at`

	return db.QueryRow(query,
		car.Make, car.Model, car.Year, car.Color, car.EngineNumber, car.ChassisNumber,
		car.Price, car.PurchasePrice, car.Sold, car.ClientID, car.SellerID, car.NumberPlate,
	).Scan(&car.ID, &car.CreatedAt, &car.UpdatedAt)
}

// carColumns is the projection every vehicle read shares.
//
// year, color, engine_number, chassis_number, purchase_price and number_plate are all nullable in
// the schema while models.Car types them as plain int, string and float64, so a single NULL in
// any of them aborted rows.Scan with "converting NULL to string is unsupported" and failed the
// whole request — taking down the vehicles inventory (HTTP 500 "Failed to fetch cars"), the
// vehicle detail lookup, the dashboard inventory panel and the expense page's relation selector
// together. This is the same exposure that a NULL-valued client record demonstrated on the
// clients endpoint, and it gets the same remedy: COALESCE at the SQL boundary, so the scan
// targets are non-NULL by construction. sold carries DEFAULT false rather than NOT NULL, and
// created_at/updated_at the same, so those are covered too.
//
// `price` remains the derived landed valuation (what the vehicle has cost: purchase plus every
// expense booked against it), which is what the inventory column labelled VALUATION shows.
//
// `sale_price` is the stored cars.price column, exposed separately and unmodified. Those two
// values are different facts about a vehicle and were being conflated: SellCar writes the agreed
// transaction value into cars.price, but this projection replaced that column with the derived
// valuation, so every read handed callers the cost basis and the sale price was unreachable
// outside SQL. The sales report reads the column directly and therefore reported the sale price,
// while the vehicle detail and the signed sale agreement showed purchase-plus-expenses in the
// same place - two different figures presented as the price of the same sale. Both meanings are
// needed, so both are returned, each under its own name.
const carColumns = `id, make, model, COALESCE(year, 0) as year, COALESCE(color, '') as color,
			  COALESCE(engine_number, '') as engine_number, COALESCE(chassis_number, '') as chassis_number,
			  (COALESCE(purchase_price, 0) + COALESCE((SELECT SUM(amount) FROM expenses WHERE car_id = cars.id), 0)) as price,
			  COALESCE(price, 0) as sale_price,
			  COALESCE(purchase_price, 0) as purchase_price, COALESCE(sold, false) as sold, client_id, seller_id,
			  COALESCE(number_plate, '') as number_plate,
			  COALESCE(created_at, updated_at, NOW()) as created_at,
			  COALESCE(updated_at, created_at, NOW()) as updated_at`

func GetAllCars(db *sql.DB, search string, sold *bool, clientID string, limit, offset int) ([]*models.Car, int, error) {
	var total int
	// COALESCE inside the predicate as well: `number_plate ILIKE $1` is NULL rather than false
	// for a row with no plate, so such a row could never match a search - not even an empty one.
	whereClause := "WHERE (make ILIKE $1 OR model ILIKE $1 OR COALESCE(number_plate, '') ILIKE $1)"
	args := []interface{}{"%" + search + "%"}
	argIdx := 1

	if sold != nil {
		argIdx++
		whereClause += fmt.Sprintf(" AND sold = $%d", argIdx)
		args = append(args, *sold)
	}

	if clientID != "" {
		argIdx++
		whereClause += fmt.Sprintf(" AND (client_id = $%d OR seller_id = $%d)", argIdx, argIdx)
		args = append(args, clientID)
	}

	countQuery := `SELECT COUNT(*) FROM cars ` + whereClause
	err := db.QueryRow(countQuery, args...).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	query := `SELECT ` + carColumns + `
			  FROM cars ` + whereClause + ` ORDER BY created_at DESC, id DESC LIMIT $` + string(rune(48+limitIdx)) + ` OFFSET $` + string(rune(48+offsetIdx))

	args = append(args, limit, offset)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var cars []*models.Car
	for rows.Next() {
		c := &models.Car{}
		if err := rows.Scan(&c.ID, &c.Make, &c.Model, &c.Year, &c.Color, &c.EngineNumber, &c.ChassisNumber, &c.Price, &c.SalePrice, &c.PurchasePrice, &c.Sold, &c.ClientID, &c.SellerID, &c.NumberPlate, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, 0, err
		}
		cars = append(cars, c)
	}
	return cars, total, nil
}

func GetCarByID(db *sql.DB, id string) (*models.Car, error) {
	c := &models.Car{}
	query := `SELECT ` + carColumns + ` FROM cars WHERE id = $1`
	err := db.QueryRow(query, id).Scan(&c.ID, &c.Make, &c.Model, &c.Year, &c.Color, &c.EngineNumber, &c.ChassisNumber, &c.Price, &c.SalePrice, &c.PurchasePrice, &c.Sold, &c.ClientID, &c.SellerID, &c.NumberPlate, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func UpdateCarSoldStatus(db *sql.DB, carID string, clientID string, sold bool, price float64) error {
	query := `UPDATE cars SET sold = $1, client_id = $2, price = $3, updated_at = NOW() WHERE id = $4`
	_, err := db.Exec(query, sold, clientID, price, carID)
	return err
}

type Installment struct {
	Amount  float64 `json:"amount"`
	DueDate string  `json:"due_date"`
}

func SellCar(db *sql.DB, carID string, buyerID string, salePrice float64, downPayment float64, overallDeadline string, installments []Installment) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Update car as sold, link buyer, set sale price
	query := `UPDATE cars SET sold = true, client_id = $1, price = $2, updated_at = NOW() WHERE id = $3 AND sold = false`
	result, err := tx.Exec(query, buyerID, salePrice, carID)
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

	// 2. Record income transaction for the amount actually paid (down payment)
	txn := &models.Transaction{
		Type:     "income",
		CarID:    &carID,
		ClientID: &buyerID,
		Amount:   downPayment,
	}
	txnQuery := `INSERT INTO transactions (type, car_id, client_id, amount, date)
				  VALUES ($1, $2, $3, $4, NOW())
				  RETURNING id, created_at`
	if err := tx.QueryRow(txnQuery, txn.Type, txn.CarID, txn.ClientID, txn.Amount).Scan(&txn.ID, &txn.CreatedAt); err != nil {
		return err
	}

	// 3. Create debt record(s) for the remaining balance
	remaining := salePrice - downPayment

	if remaining > 0 {
		if len(installments) > 0 {
			// Create one debt per installment
			for _, inst := range installments {
				if inst.Amount <= 0 {
					continue
				}

				debt := &models.Debt{
					ClientID:         buyerID,
					CarID:            carID,
					RemainingBalance: inst.Amount,
					Status:           "active",
				}

				// Parse due date
				if inst.DueDate != "" {
					t, err := time.Parse(time.RFC3339, inst.DueDate)
					if err == nil {
						debt.PaymentDeadline = t
						debt.NextPaymentDate = t
					}
				}

				// Default deadline if not provided — use overall deadline or 30 days from now
				if debt.PaymentDeadline.IsZero() {
					if overallDeadline != "" {
						t, err := time.Parse(time.RFC3339, overallDeadline)
						if err == nil {
							debt.PaymentDeadline = t
							debt.NextPaymentDate = t
						}
					}
					if debt.PaymentDeadline.IsZero() {
						debt.PaymentDeadline = time.Now().AddDate(0, 0, 30)
						debt.NextPaymentDate = debt.PaymentDeadline
					}
				}

				debtQuery := `INSERT INTO debts (client_id, car_id, remaining_balance, payment_deadline, next_payment_date, status, updated_at)
							   VALUES ($1, $2, $3, $4, $5, $6, NOW())
							   RETURNING id, created_at, updated_at`
				if err := tx.QueryRow(debtQuery, debt.ClientID, debt.CarID, debt.RemainingBalance, debt.PaymentDeadline, debt.NextPaymentDate, debt.Status).
					Scan(&debt.ID, &debt.CreatedAt, &debt.UpdatedAt); err != nil {
					return err
				}
			}
		} else {
			// Create a single debt for the full remaining balance
			debt := &models.Debt{
				ClientID:         buyerID,
				CarID:            carID,
				RemainingBalance: remaining,
				Status:           "active",
			}

			// Parse overall deadline
			if overallDeadline != "" {
				t, err := time.Parse(time.RFC3339, overallDeadline)
				if err == nil {
					debt.PaymentDeadline = t
					debt.NextPaymentDate = t
				}
			}

			// Default to 30 days from now
			if debt.PaymentDeadline.IsZero() {
				debt.PaymentDeadline = time.Now().AddDate(0, 0, 30)
				debt.NextPaymentDate = debt.PaymentDeadline
			}

			debtQuery := `INSERT INTO debts (client_id, car_id, remaining_balance, payment_deadline, next_payment_date, status, updated_at)
						   VALUES ($1, $2, $3, $4, $5, $6, NOW())
						   RETURNING id, created_at, updated_at`
			if err := tx.QueryRow(debtQuery, debt.ClientID, debt.CarID, debt.RemainingBalance, debt.PaymentDeadline, debt.NextPaymentDate, debt.Status).
				Scan(&debt.ID, &debt.CreatedAt, &debt.UpdatedAt); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func GetSaleAgreementData(db *sql.DB, carID string) (map[string]interface{}, error) {
	data := make(map[string]interface{})

	// Get car details
	car, err := GetCarByID(db, carID)
	if err != nil {
		return nil, err
	}
	data["car"] = car

	// Get buyer (client_id on car)
	if car.ClientID != nil {
		buyer, err := GetClientByID(db, *car.ClientID)
		if err == nil {
			data["buyer"] = buyer
		}
	}

	// Get seller if exists
	if car.SellerID != nil {
		seller, err := GetClientByID(db, *car.SellerID)
		if err == nil {
			data["seller"] = seller
		}
	}

	// Get installments (debts) for this car + buyer.
	//
	// Each installment is reported with BOTH figures, because the agreement needs them for
	// different purposes and they are not the same number once a payment has been made:
	//
	//   - "scheduled" is what the instalment was agreed at: its remaining balance plus every
	//     payment already recorded against it. This is the schedule the buyer signed, so it is
	//     what the contract has to state, and it is what makes the document reconcile - the
	//     scheduled amounts sum to the financed balance (sale price less down payment).
	//   - "outstanding" is what is still owed on it today.
	//
	// Only the second existed, under the name "amount", and the agreement printed it as the
	// instalment schedule. That made the signed document change every time a payment was
	// recorded: the instalment rows shrank, their total drifted away from the balance financed
	// shown three lines above it, and a fully paid sale printed a schedule of zeros. Deriving
	// the scheduled figure from the payments is exact - the transactions table records every
	// payment against the debt that produced it - so nothing has to be stored to fix it.
	//
	// Only 'income' rows count towards the payments half of that sum, because only those are
	// payments: RecordDebtPayment writes type='income' with the debt_id set, and the down-payment
	// query below already relies on the same convention. Summing every transaction that merely
	// carries the debt_id instead swept in a 'sale' row that had been linked to an instalment,
	// which inflated that instalment's scheduled figure to more than the whole financed balance
	// and made the document report that it did not reconcile when it did.
	//
	// Ordered by due date. SellCar inserts every instalment of a sale inside one transaction, so
	// they all carry an identical created_at, and ordering on that alone left the row order of
	// the printed schedule up to the planner - the same sale genuinely came back in different
	// orders on consecutive queries, listing due dates out of sequence. created_at and id are
	// kept as tiebreakers so two instalments falling due on the same date still print in a
	// fixed order rather than an arbitrary one.
	if car.ClientID != nil {
		rows, err := db.Query(`SELECT d.id, d.remaining_balance,
									  d.remaining_balance + COALESCE((SELECT SUM(t.amount) FROM transactions t WHERE t.debt_id = d.id AND t.type = 'income'), 0) AS scheduled,
									  d.payment_deadline, d.next_payment_date, d.status, d.created_at
							   FROM debts d WHERE d.car_id = $1 AND d.client_id = $2
							   ORDER BY d.payment_deadline ASC, d.created_at ASC, d.id ASC`, carID, *car.ClientID)
		if err == nil {
			defer rows.Close()
			var installments []map[string]interface{}
			var scheduledTotal, outstandingTotal float64
			for rows.Next() {
				var id string
				var balance, scheduled float64
				var deadline, nextPayment, createdAt time.Time
				var status string
				if err := rows.Scan(&id, &balance, &scheduled, &deadline, &nextPayment, &status, &createdAt); err == nil {
					scheduledTotal += scheduled
					outstandingTotal += balance
					installments = append(installments, map[string]interface{}{
						"id": id,
						// "amount" keeps its established meaning of the outstanding balance so
						// no existing consumer changes behaviour; the agreement reads the two
						// explicit keys below.
						"amount":            balance,
						"outstanding":       balance,
						"scheduled":         scheduled,
						"payment_deadline":  deadline,
						"next_payment_date": nextPayment,
						"status":            status,
					})
				}
			}
			data["installments"] = installments
			data["installments_scheduled_total"] = scheduledTotal
			data["installments_outstanding_total"] = outstandingTotal
		}
	}

	// Get total down payment from transactions
	var downPayment sql.NullFloat64
	err = db.QueryRow(`SELECT COALESCE(SUM(amount), 0) FROM transactions WHERE car_id = $1 AND type = 'income' AND debt_id IS NULL`, carID).Scan(&downPayment)
	if err == nil {
		data["down_payment"] = downPayment.Float64
	} else {
		data["down_payment"] = 0.0
	}

	// The date the sale was actually recorded, taken from the earliest income transaction that
	// is not a debt payment - the down-payment entry SellCar writes inside the sale transaction.
	//
	// The agreement used time.Now() for this, so the contract stated that the sale happened on
	// whatever day it was printed: reprinting a sale from three months ago produced a document
	// dated today, over the same signatures. A sale date is a fact about the transaction, and
	// this is where the transaction recorded it. Left absent when there is no such transaction,
	// and the handler falls back to the vehicle's own last-modified timestamp.
	var saleDate sql.NullTime
	if err := db.QueryRow(`SELECT MIN(date) FROM transactions WHERE car_id = $1 AND type = 'income' AND debt_id IS NULL`, carID).Scan(&saleDate); err == nil && saleDate.Valid {
		data["sale_date"] = saleDate.Time
	}

	return data, nil
}

func GetDashboardStats(db *sql.DB) (map[string]interface{}, error) {
	stats := make(map[string]interface{})

	// Total Cars (not sold)
	var totalCars int
	err := db.QueryRow("SELECT COUNT(*) FROM cars WHERE sold = false").Scan(&totalCars)
	if err != nil {
		return nil, err
	}
	stats["total_cars"] = totalCars

	// Total Value (sum of purchase_price + expenses of all cars)
	var totalValue sql.NullFloat64
	err = db.QueryRow("SELECT SUM(COALESCE(purchase_price, 0)) + COALESCE((SELECT SUM(amount) FROM expenses), 0) FROM cars").Scan(&totalValue)
	if err != nil {
		return nil, err
	}
	stats["total_value"] = totalValue.Float64

	// Total Profit (Since there is no complex transaction tracking yet,
	// we'll sum (price - expenses) for sold cars or just sum transactions)
	var totalProfit sql.NullFloat64
	err = db.QueryRow("SELECT SUM(amount) FROM transactions WHERE type = 'income'").Scan(&totalProfit)
	if err != nil {
		// If transactions table doesn't exist or fail, fallback to 0
		stats["total_profit"] = 0.0
	} else {
		stats["total_profit"] = totalProfit.Float64
	}

	// Total Debt (sum of remaining balance in debts)
	var totalDebt sql.NullFloat64
	err = db.QueryRow("SELECT SUM(remaining_balance) FROM debts WHERE status != 'paid'").Scan(&totalDebt)
	if err != nil {
		return nil, err
	}
	stats["total_debt"] = totalDebt.Float64

	// Overdue Debts Count (past payment_deadline and not fully paid)
	var overdueCount sql.NullInt64
	err = db.QueryRow("SELECT COUNT(*) FROM debts WHERE status != 'paid' AND payment_deadline < NOW()").Scan(&overdueCount)
	if err != nil {
		stats["overdue_debt_count"] = 0
	} else {
		stats["overdue_debt_count"] = int(overdueCount.Int64)
	}

	return stats, nil
}
