package database

import (
	"database/sql"
	"mms/app/models"
)

func CreateTransaction(db *sql.DB, txn *models.Transaction) error {
	query := `INSERT INTO transactions (type, car_id, client_id, amount, date)
			  VALUES ($1, $2, $3, $4, $5)
			  RETURNING id, created_at`

	return db.QueryRow(query, txn.Type, txn.CarID, txn.ClientID, txn.Amount, txn.Date).Scan(
		&txn.ID, &txn.CreatedAt,
	)
}
