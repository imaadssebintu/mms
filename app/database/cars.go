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

func GetAllCars(db *sql.DB, search string, sold *bool, clientID string, limit, offset int) ([]*models.Car, int, error) {
	var total int
	whereClause := "WHERE (make ILIKE $1 OR model ILIKE $1 OR number_plate ILIKE $1)"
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
	query := `SELECT id, make, model, year, color, engine_number, chassis_number, 
			  (COALESCE(purchase_price, 0) + COALESCE((SELECT SUM(amount) FROM expenses WHERE car_id = cars.id), 0)) as price, 
			  purchase_price, sold, client_id, seller_id, number_plate, created_at, updated_at
			  FROM cars ` + whereClause + ` ORDER BY created_at DESC LIMIT $` + string(rune(48+limitIdx)) + ` OFFSET $` + string(rune(48+offsetIdx))

	args = append(args, limit, offset)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var cars []*models.Car
	for rows.Next() {
		c := &models.Car{}
		if err := rows.Scan(&c.ID, &c.Make, &c.Model, &c.Year, &c.Color, &c.EngineNumber, &c.ChassisNumber, &c.Price, &c.PurchasePrice, &c.Sold, &c.ClientID, &c.SellerID, &c.NumberPlate, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, 0, err
		}
		cars = append(cars, c)
	}
	return cars, total, nil
}

func GetCarByID(db *sql.DB, id string) (*models.Car, error) {
	c := &models.Car{}
	query := `SELECT id, make, model, year, color, engine_number, chassis_number, 
			  (COALESCE(purchase_price, 0) + COALESCE((SELECT SUM(amount) FROM expenses WHERE car_id = cars.id), 0)) as price, 
			  purchase_price, sold, client_id, seller_id, number_plate, created_at, updated_at 
			  FROM cars WHERE id = $1`
	err := db.QueryRow(query, id).Scan(&c.ID, &c.Make, &c.Model, &c.Year, &c.Color, &c.EngineNumber, &c.ChassisNumber, &c.Price, &c.PurchasePrice, &c.Sold, &c.ClientID, &c.SellerID, &c.NumberPlate, &c.CreatedAt, &c.UpdatedAt)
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

	// Get installments (debts) for this car + buyer
	if car.ClientID != nil {
		rows, err := db.Query(`SELECT id, remaining_balance, payment_deadline, next_payment_date, status, created_at
							   FROM debts WHERE car_id = $1 AND client_id = $2
							   ORDER BY created_at ASC`, carID, *car.ClientID)
		if err == nil {
			defer rows.Close()
			var installments []map[string]interface{}
			for rows.Next() {
				var id string
				var balance float64
				var deadline, nextPayment, createdAt time.Time
				var status string
				if err := rows.Scan(&id, &balance, &deadline, &nextPayment, &status, &createdAt); err == nil {
					installments = append(installments, map[string]interface{}{
						"id":                id,
						"amount":            balance,
						"payment_deadline":  deadline,
						"next_payment_date": nextPayment,
						"status":            status,
					})
				}
			}
			data["installments"] = installments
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
