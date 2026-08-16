package database

import (
	"database/sql"
	"fmt"
	"mms/app/models"
)

func CreateExpense(db *sql.DB, expense *models.Expense) error {
	query := `INSERT INTO expenses (date, amount, category, description, car_id, client_id)
			  VALUES ($1, $2, $3, $4, $5, $6)
			  RETURNING id, created_at`

	return db.QueryRow(query, expense.Date, expense.Amount, expense.Category, expense.Description, expense.CarID, expense.ClientID).Scan(
		&expense.ID, &expense.CreatedAt,
	)
}

func GetExpensesByCarID(db *sql.DB, carID string) ([]*models.Expense, error) {
	// Same NULL-tolerance requirement as GetAllExpenses, covering the two nullable text
	// columns and the nullable created_at timestamp alike.
	query := `SELECT e.id, e.date, e.amount, COALESCE(e.category, '') as category, COALESCE(e.description, '') as description, e.car_id, e.client_id, COALESCE(e.created_at, e.date) as created_at,
					 COALESCE(c.number_plate, '') as car_plate
			  FROM expenses e
			  LEFT JOIN cars c ON e.car_id = c.id
			  WHERE e.car_id = $1 ORDER BY e.date DESC, e.id DESC`

	rows, err := db.Query(query, carID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var expenses []*models.Expense
	for rows.Next() {
		e := &models.Expense{}
		if err := rows.Scan(&e.ID, &e.Date, &e.Amount, &e.Category, &e.Description, &e.CarID, &e.ClientID, &e.CreatedAt, &e.CarPlate); err != nil {
			return nil, err
		}
		expenses = append(expenses, e)
	}
	return expenses, nil
}

func GetAllExpenses(db *sql.DB, search string, clientID string, limit, offset int) ([]*models.Expense, int, error) {
	var total int
	var args []interface{}
	var whereClause string

	searchQuery := "%" + search + "%"

	if search != "" && clientID != "" {
		whereClause = `WHERE e.client_id = $1 AND (e.category ILIKE $2 OR e.description ILIKE $2 OR COALESCE(c.number_plate, '') ILIKE $2 OR COALESCE(cl.name, '') ILIKE $2)`
		args = []interface{}{clientID, searchQuery}
	} else if clientID != "" {
		whereClause = `WHERE e.client_id = $1`
		args = []interface{}{clientID}
	} else if search != "" {
		whereClause = `WHERE e.category ILIKE $1 OR e.description ILIKE $1 OR COALESCE(c.number_plate, '') ILIKE $1 OR COALESCE(cl.name, '') ILIKE $1`
		args = []interface{}{searchQuery}
	} else {
		whereClause = ""
	}

	countQuery := `SELECT COUNT(*) FROM expenses e
				   LEFT JOIN cars c ON e.car_id = c.id
				   LEFT JOIN clients cl ON e.client_id = cl.id ` + whereClause
	err := db.QueryRow(countQuery, args...).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	// argIdx is the number of placeholders already consumed by whereClause, so the
	// pagination placeholders continue from argIdx+1. Deriving BOTH the placeholder
	// numbers and the bound argument slice from the same `args` value is what keeps
	// them from drifting apart (same pattern as GetDebts).
	argIdx := len(args)
	// category, description and created_at are all nullable in the authoritative schema
	// (init.sql L62-63 and L65 - a DEFAULT is not a NOT NULL constraint), while
	// models.Expense declares them as plain string, string and time.Time. A NULL in any
	// of the three aborts rows.Scan for the whole page with "converting NULL to string
	// is unsupported" or "unsupported Scan, storing driver.Value type <nil> into type
	// *time.Time". COALESCE all three at the SQL boundary, exactly as car_plate and
	// client_name already are; e.date is NOT NULL and also TIMESTAMP WITH TIME ZONE, so
	// it is a type-exact fallback that keeps the column name and position unchanged.
	query := `SELECT e.id, e.date, e.amount, COALESCE(e.category, '') as category, COALESCE(e.description, '') as description, e.car_id, e.client_id, COALESCE(e.created_at, e.date) as created_at,
					 COALESCE(c.number_plate, '') as car_plate,
					 COALESCE(cl.name, '') as client_name
			  FROM expenses e
			  LEFT JOIN cars c ON e.car_id = c.id
			  LEFT JOIN clients cl ON e.client_id = cl.id ` + whereClause + fmt.Sprintf(` ORDER BY e.date DESC, e.id DESC LIMIT $%d OFFSET $%d`, argIdx+1, argIdx+2)

	// The sort carries e.id as a tiebreaker. date alone is not a total order - the ledger
	// legitimately holds several rows on one timestamp - and LIMIT/OFFSET over a partial
	// order lets PostgreSQL return rows in a different sequence for each page request, so a
	// row could appear on two consecutive pages of an infinite scroll or on neither. id is
	// unique, so appending it makes the sequence total and every page deterministic without
	// changing the visible date ordering.
	// Bind the WHERE arguments together with the pagination arguments. The fixed
	// (searchQuery, limit, offset) triple this call used to pass lined up with the
	// generated statement in the search-only branch alone, and the other three branches
	// each failed differently. With no filters it supplied one value too many for the two
	// pagination placeholders, and with both filters one too few for four, so PostgreSQL
	// refused the bind: pq: got 3 parameters but the statement requires 2, and the same
	// message ending in 4. With a client filter alone the count happened to match but the
	// order did not, so searchQuery was bound to the uuid placeholder: pq: invalid input
	// syntax for type uuid: "%%". All three answered HTTP 500. Deriving queryArgs from the
	// same args slice that numbered the placeholders keeps count and order aligned.
	queryArgs := append(args, limit, offset)
	rows, err := db.Query(query, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var expenses []*models.Expense
	for rows.Next() {
		e := &models.Expense{}
		if err := rows.Scan(&e.ID, &e.Date, &e.Amount, &e.Category, &e.Description, &e.CarID, &e.ClientID, &e.CreatedAt, &e.CarPlate, &e.ClientName); err != nil {
			return nil, 0, err
		}
		expenses = append(expenses, e)
	}
	return expenses, total, nil
}

func UpdateExpense(db *sql.DB, id string, expense *models.Expense) error {
	query := `UPDATE expenses SET date=$1, amount=$2, category=$3, description=$4, car_id=$5, client_id=$6 WHERE id=$7`
	result, err := db.Exec(query, expense.Date, expense.Amount, expense.Category, expense.Description, expense.CarID, expense.ClientID, id)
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

func GetExpenseByID(db *sql.DB, id string) (*models.Expense, error) {
	// The expenses page's edit and delete modals load a single record through this
	// function, so the same NULL-scan exposure exists on that path. COALESCE the two
	// nullable text columns and the nullable created_at timestamp here too.
	query := `SELECT e.id, e.date, e.amount, COALESCE(e.category, '') as category, COALESCE(e.description, '') as description, e.car_id, e.client_id, COALESCE(e.created_at, e.date) as created_at,
					 COALESCE(c.number_plate, '') as car_plate,
					 COALESCE(cl.name, '') as client_name
			  FROM expenses e
			  LEFT JOIN cars c ON e.car_id = c.id
			  LEFT JOIN clients cl ON e.client_id = cl.id
			  WHERE e.id = $1`

	e := &models.Expense{}
	err := db.QueryRow(query, id).Scan(&e.ID, &e.Date, &e.Amount, &e.Category, &e.Description, &e.CarID, &e.ClientID, &e.CreatedAt, &e.CarPlate, &e.ClientName)
	if err == sql.ErrNoRows {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

func DeleteExpense(db *sql.DB, id string) error {
	result, err := db.Exec(`DELETE FROM expenses WHERE id=$1`, id)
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
