package database

import (
	"database/sql"
	"mms/app/models"
)

func CreateClient(db *sql.DB, client *models.Client) error {
	query := `INSERT INTO clients (name, email, phone, address, notes, updated_at)
			  VALUES ($1, $2, $3, $4, $5, NOW())
			  RETURNING id, created_at, updated_at`

	return db.QueryRow(query, client.Name, client.Email, client.Phone, client.Address, client.Notes).Scan(
		&client.ID, &client.CreatedAt, &client.UpdatedAt,
	)
}

// clientColumns is the projection every client read shares.
//
// email, phone, address and notes are all nullable in the schema (init.sql declares them
// without NOT NULL) while models.Client types them as plain strings, so a single NULL in any of
// them aborted rows.Scan with "converting NULL to string is unsupported" and failed the WHOLE
// request: one client record with no e-mail address took down the clients directory (HTTP 500
// "Failed to fetch clients"), the client detail lookup, and the expense page's own relation
// selector, which loads this same endpoint and was left offering nothing at all. created_at and
// updated_at carry DEFAULT NOW() rather than NOT NULL, so they are covered too; they fall back
// to each other and finally to NOW(), which keeps the column types exact. COALESCE at the SQL
// boundary is the remedy this project already uses for the nullable expense and user columns.
const clientColumns = `id, name, COALESCE(email, '') as email, COALESCE(phone, '') as phone,
			  COALESCE(address, '') as address, COALESCE(notes, '') as notes,
			  COALESCE(created_at, updated_at, NOW()) as created_at,
			  COALESCE(updated_at, created_at, NOW()) as updated_at`

func GetAllClients(db *sql.DB, search string, limit, offset int) ([]*models.Client, int, error) {
	var total int
	countQuery := `SELECT COUNT(*) FROM clients WHERE name ILIKE $1 OR COALESCE(phone, '') ILIKE $1`
	err := db.QueryRow(countQuery, "%"+search+"%").Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	// name is not unique, so ordering by it alone is a partial order: LIMIT/OFFSET over a
	// partial order lets PostgreSQL return rows in a different sequence per page, so a client
	// could appear on two consecutive pages of the infinite scroll or on neither. id is unique,
	// which makes the sequence total and every page deterministic.
	query := `SELECT ` + clientColumns + `
			  FROM clients WHERE name ILIKE $1 OR COALESCE(phone, '') ILIKE $1
			  ORDER BY name ASC, id ASC LIMIT $2 OFFSET $3`

	rows, err := db.Query(query, "%"+search+"%", limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var clients []*models.Client
	for rows.Next() {
		c := &models.Client{}
		if err := rows.Scan(&c.ID, &c.Name, &c.Email, &c.Phone, &c.Address, &c.Notes, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, 0, err
		}
		clients = append(clients, c)
	}
	return clients, total, nil
}

func GetClientByID(db *sql.DB, id string) (*models.Client, error) {
	c := &models.Client{}
	// Same NULL-tolerance requirement as the list above: this lookup backs the edit and delete
	// modals, and a client with a NULL column reported itself as "Client not found".
	query := `SELECT ` + clientColumns + ` FROM clients WHERE id = $1`
	err := db.QueryRow(query, id).Scan(&c.ID, &c.Name, &c.Email, &c.Phone, &c.Address, &c.Notes, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func UpdateClient(db *sql.DB, id string, client *models.Client) error {
	query := `UPDATE clients SET name=$1, email=$2, phone=$3, address=$4, notes=$5, updated_at=NOW() WHERE id=$6`
	result, err := db.Exec(query, client.Name, client.Email, client.Phone, client.Address, client.Notes, id)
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

// ClientDependents counts what a client delete would take with it, and what it would detach.
//
// debts.client_id and debts.car_id are both declared ON DELETE CASCADE, so deleting a client
// silently deleted that client's receivables as well: one DELETE removed the client AND an
// active debt, with no warning in the confirmation, no record of the collateral loss and no way
// to recover the amount owed. The counts here are what makes that visible before it happens.
type ClientDependents struct {
	ActiveDebts       int     `json:"active_debts"`
	SettledDebts      int     `json:"settled_debts"`
	OutstandingAmount float64 `json:"outstanding_amount"`
	Cars              int     `json:"cars"`
	Expenses          int     `json:"expenses"`
	Transactions      int     `json:"transactions"`
}

// Total reports whether anything at all depends on the client.
func (d ClientDependents) Total() int {
	return d.ActiveDebts + d.SettledDebts + d.Cars + d.Expenses + d.Transactions
}

// CountClientDependents reports every row that references the client, split by what deleting
// the client would do to it. Debts CASCADE (they are destroyed); cars, expenses and
// transactions are ON DELETE SET NULL (they survive, detached), which is a different and much
// less severe consequence — so they are counted separately rather than lumped together.
func CountClientDependents(db *sql.DB, id string) (ClientDependents, error) {
	var d ClientDependents
	query := `SELECT
			  (SELECT COUNT(*) FROM debts WHERE client_id = $1 AND status <> 'paid'),
			  (SELECT COUNT(*) FROM debts WHERE client_id = $1 AND status = 'paid'),
			  (SELECT COALESCE(SUM(remaining_balance), 0) FROM debts WHERE client_id = $1 AND status <> 'paid'),
			  (SELECT COUNT(*) FROM cars WHERE client_id = $1 OR seller_id = $1),
			  (SELECT COUNT(*) FROM expenses WHERE client_id = $1),
			  (SELECT COUNT(*) FROM transactions WHERE client_id = $1)`
	err := db.QueryRow(query, id).Scan(&d.ActiveDebts, &d.SettledDebts, &d.OutstandingAmount,
		&d.Cars, &d.Expenses, &d.Transactions)
	return d, err
}

func DeleteClient(db *sql.DB, id string) error {
	result, err := db.Exec(`DELETE FROM clients WHERE id=$1`, id)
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

func GetClientByNameAndPhone(db *sql.DB, name, phone string) (*models.Client, error) {
	c := &models.Client{}
	// Reached from the vehicle-registration path when a seller is entered by hand; it needs the
	// same NULL tolerance, otherwise an existing seller with a NULL column is reported as absent
	// and a duplicate client record is created beside it.
	query := `SELECT ` + clientColumns + ` FROM clients WHERE name = $1 AND COALESCE(phone, '') = $2 LIMIT 1`
	err := db.QueryRow(query, name, phone).Scan(&c.ID, &c.Name, &c.Email, &c.Phone, &c.Address, &c.Notes, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}
