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
	query := `SELECT e.id, e.date, e.amount, e.category, e.description, e.car_id, e.client_id, e.created_at,
					 COALESCE(c.number_plate, '') as car_plate
			  FROM expenses e
			  LEFT JOIN cars c ON e.car_id = c.id
			  WHERE e.car_id = $1 ORDER BY e.date DESC`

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
	argIdx := 0

	searchQuery := "%" + search + "%"

	if search != "" && clientID != "" {
		argIdx = 2
		whereClause = `WHERE e.client_id = $1 AND (e.category ILIKE $2 OR e.description ILIKE $2 OR COALESCE(c.number_plate, '') ILIKE $2 OR COALESCE(cl.name, '') ILIKE $2)`
		args = []interface{}{clientID, searchQuery}
	} else if clientID != "" {
		argIdx = 1
		whereClause = `WHERE e.client_id = $1`
		args = []interface{}{clientID}
	} else if search != "" {
		argIdx = 1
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

	argIdx = len(args)
	query := `SELECT e.id, e.date, e.amount, e.category, e.description, e.car_id, e.client_id, e.created_at,
					 COALESCE(c.number_plate, '') as car_plate,
					 COALESCE(cl.name, '') as client_name
			  FROM expenses e
			  LEFT JOIN cars c ON e.car_id = c.id
			  LEFT JOIN clients cl ON e.client_id = cl.id ` + whereClause + fmt.Sprintf(` ORDER BY e.date DESC LIMIT $%d OFFSET $%d`, argIdx+1, argIdx+2)

	rows, err := db.Query(query, searchQuery, limit, offset)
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
	query := `SELECT e.id, e.date, e.amount, e.category, e.description, e.car_id, e.client_id, e.created_at,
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
