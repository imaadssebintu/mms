package models

import (
	"time"
)

type Car struct {
	ID            string `json:"id"`
	Make          string `json:"make"`
	Model         string `json:"model"`
	Year          int    `json:"year"`
	Color         string `json:"color"`
	EngineNumber  string `json:"engine_number"`
	ChassisNumber string `json:"chassis_number"`
	// Price is the LANDED VALUATION: what the vehicle has cost the business, i.e. its
	// purchase price plus every expense booked against it. The vehicles list, the inventory
	// valuation and the margin calculations all mean this.
	Price float64 `json:"price"`
	// SalePrice is the agreed transaction value recorded when the vehicle was sold, read
	// straight from the cars.price column that SellCar writes.
	//
	// It has to be a field of its own because the read projection replaces that column with
	// the derived valuation above, which meant the figure the sale was actually agreed at was
	// discarded on the way out of the database and could not be recovered by any caller. The
	// sale agreement - a document the buyer signs - therefore printed the cost basis where the
	// price belonged, and the sales report (which reads the stored column directly in SQL)
	// disagreed with it for every sold vehicle. Zero for a vehicle that has not been sold.
	SalePrice     float64   `json:"sale_price"`
	PurchasePrice float64   `json:"purchase_price"`
	Sold          bool      `json:"sold"`
	ClientID      *string   `json:"client_id"`
	SellerID      *string   `json:"seller_id"`
	NumberPlate   string    `json:"number_plate"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}
