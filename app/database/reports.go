package database

import (
	"database/sql"
	"fmt"
	"strings"
)

type SalesReport struct {
	TotalRevenue float64                    `json:"total_revenue"`
	TotalSold    int                        `json:"total_sold"`
	RecentSales  []map[string]interface{}   `json:"recent_sales"`
}

type ExpenseReport struct {
	TotalSpend float64                      `json:"total_spend"`
	TotalCount int                          `json:"total_count"`
	ByCategory []map[string]interface{}     `json:"by_category"`
}

type FleetReport struct {
	TotalCars      int     `json:"total_cars"`
	AvailableCars  int     `json:"available_cars"`
	SoldCars       int     `json:"sold_cars"`
	TotalValuation float64 `json:"total_valuation"`
	AvgMargin      float64 `json:"avg_margin"`
	SoldInPeriod   int     `json:"sold_in_period"`
}

func buildDateClause(from, to string, column string) (string, []interface{}) {
	var clauses []string
	var args []interface{}
	argIdx := 1

	if from != "" {
		clauses = append(clauses, fmt.Sprintf("%s >= $%d", column, argIdx))
		args = append(args, from)
		argIdx++
	}
	if to != "" {
		// Every column this clause is built against is a timestamp, while `to` is a calendar
		// date from a date picker. Comparing `timestamp <= '2026-08-14'` compares against
		// midnight at the START of that day, so a report filtered up to the 14th silently
		// excluded everything recorded during the 14th: a sale made that afternoon vanished from
		// a 1-14 August range, and the expenses page's own month-to-date tiles - which pass
		// today as `to` - omitted every expense timestamped after midnight today. Comparing
		// against the start of the following day instead makes the end date inclusive of its
		// whole day, which is what selecting it means. The cast keeps the parameter a date, so
		// the arithmetic is date arithmetic rather than string concatenation.
		clauses = append(clauses, fmt.Sprintf("%s < ($%d::date + 1)", column, argIdx))
		args = append(args, to)
		argIdx++
	}

	if len(clauses) == 0 {
		return "", nil
	}
	return " AND " + strings.Join(clauses, " AND "), args
}

func GetSalesReport(db *sql.DB, from, to string) (*SalesReport, error) {
	report := &SalesReport{}

	dateClause, dateArgs := buildDateClause(from, to, "c.updated_at")

	totalQuery := fmt.Sprintf("SELECT COALESCE(SUM(price), 0) FROM cars c WHERE c.sold = true%s", dateClause)
	err := db.QueryRow(totalQuery, dateArgs...).Scan(&report.TotalRevenue)
	if err != nil {
		return nil, err
	}

	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM cars c WHERE c.sold = true%s", dateClause)
	err = db.QueryRow(countQuery, dateArgs...).Scan(&report.TotalSold)
	if err != nil {
		return nil, err
	}

	rowsQuery := fmt.Sprintf(`
		SELECT c.id, c.make, c.model, c.year, c.number_plate, c.price, c.sold, c.updated_at,
			   COALESCE(cl.name, 'Unknown') as client_name, COALESCE(cl.phone, '') as client_phone
		FROM cars c
		LEFT JOIN clients cl ON c.client_id = cl.id
		WHERE c.sold = true%s
		ORDER BY c.updated_at DESC LIMIT 10
	`, dateClause)
	rows, err := db.Query(rowsQuery, dateArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id, make, model, numberPlate, clientName, clientPhone string
		var year int
		var price float64
		var sold bool
		var updatedAt interface{}

		if err := rows.Scan(&id, &make, &model, &year, &numberPlate, &price, &sold, &updatedAt, &clientName, &clientPhone); err != nil {
			return nil, err
		}

		report.RecentSales = append(report.RecentSales, map[string]interface{}{
			"id":           id,
			"make":         make,
			"model":        model,
			"year":         year,
			"number_plate": numberPlate,
			"price":        price,
			"client_name":  clientName,
			"client_phone": clientPhone,
			"sold_date":    updatedAt,
		})
	}

	return report, nil
}

func GetExpenseReport(db *sql.DB, from, to string) (*ExpenseReport, error) {
	report := &ExpenseReport{}

	dateClause, dateArgs := buildDateClause(from, to, "e.date")

	totalQuery := fmt.Sprintf("SELECT COALESCE(SUM(amount), 0), COUNT(*) FROM expenses e WHERE 1=1%s", dateClause)
	err := db.QueryRow(totalQuery, dateArgs...).Scan(&report.TotalSpend, &report.TotalCount)
	if err != nil {
		return nil, err
	}

	// NULLIF(category, '') before the COALESCE, so an EMPTY category folds onto General
	// alongside a NULL one. COALESCE alone only substitutes for NULL, so a row whose
	// category was stored as an empty string - which the column permits and the API used
	// to accept - was grouped under '' and appeared in this report as an extra bucket with
	// no name, while the General bucket lost that row's amount. The two figures an operator
	// reads together, the ledger's General chip and this report's General row, therefore
	// disagreed with nothing on screen to explain why. The write paths now normalise a
	// blank category to General as well; this clause is what makes rows already stored
	// that way report correctly, and TRIM guards the whitespace-only case the writes fold
	// too so historical and new rows land in the same bucket.
	categoryQuery := fmt.Sprintf(`
		SELECT COALESCE(NULLIF(TRIM(category), ''), 'General') as cat, COALESCE(SUM(amount), 0) as total, COUNT(*) as cnt
		FROM expenses e
		WHERE 1=1%s
		GROUP BY cat
		ORDER BY total DESC
	`, dateClause)
	rows, err := db.Query(categoryQuery, dateArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var cat string
		var total, cnt float64
		if err := rows.Scan(&cat, &total, &cnt); err != nil {
			return nil, err
		}

		percentage := 0.0
		if report.TotalSpend > 0 {
			percentage = (total / report.TotalSpend) * 100
		}

		report.ByCategory = append(report.ByCategory, map[string]interface{}{
			"category":   cat,
			"total":      total,
			"count":      cnt,
			"percentage": percentage,
		})
	}

	return report, nil
}

func GetFleetReport(db *sql.DB, from, to string) (*FleetReport, error) {
	report := &FleetReport{}

	// Total cars (no date filter - snapshot)
	err := db.QueryRow(`SELECT COUNT(*) FROM cars`).Scan(&report.TotalCars)
	if err != nil {
		return nil, err
	}

	// Available (not sold) - snapshot
	err = db.QueryRow(`SELECT COUNT(*) FROM cars WHERE sold = false`).Scan(&report.AvailableCars)
	if err != nil {
		return nil, err
	}

	// Sold - unfiltered (total sold ever)
	err = db.QueryRow(`SELECT COUNT(*) FROM cars WHERE sold = true`).Scan(&report.SoldCars)
	if err != nil {
		return nil, err
	}

	// Sold in filtered period - with optional date filter
	periodClause, periodArgs := buildDateClause(from, to, "updated_at")
	periodQuery := fmt.Sprintf("SELECT COUNT(*) FROM cars WHERE sold = true%s", periodClause)
	err = db.QueryRow(periodQuery, periodArgs...).Scan(&report.SoldInPeriod)
	if err != nil {
		return nil, err
	}

	// Total valuation (purchase_price + expenses for available cars) - snapshot
	var totalVal sql.NullFloat64
	err = db.QueryRow(`
		SELECT COALESCE(SUM(COALESCE(purchase_price, 0)), 0) +
			   COALESCE((SELECT SUM(amount) FROM expenses WHERE car_id IN (SELECT id FROM cars WHERE sold = false)), 0)
		FROM cars WHERE sold = false
	`).Scan(&totalVal)
	if err != nil {
		return nil, err
	}
	report.TotalValuation = totalVal.Float64

	// Average margin - with optional date filter
	marginClause, marginArgs := buildDateClause(from, to, "updated_at")
	marginQuery := fmt.Sprintf(`
		SELECT COALESCE(AVG(
			CASE WHEN COALESCE(purchase_price, 0) > 0
				THEN ((price - purchase_price) / purchase_price) * 100
				ELSE 0
			END
		), 0) FROM cars WHERE sold = true AND purchase_price > 0%s
	`, marginClause)
	var avgMargin sql.NullFloat64
	err = db.QueryRow(marginQuery, marginArgs...).Scan(&avgMargin)
	if err != nil {
		report.AvgMargin = 0
	} else {
		report.AvgMargin = avgMargin.Float64
	}

	return report, nil
}
