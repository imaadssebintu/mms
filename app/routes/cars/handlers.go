package cars

import (
	"fmt"
	"mms/app/config"
	"mms/app/database"
	"mms/app/models"
	"time"

	"github.com/gofiber/fiber/v2"
)

func ShowCars(c *fiber.Ctx) error {
	user := c.Locals("user")
	return c.Render("cars", fiber.Map{
		"Title":       "Vehicles",
		"CurrentPage": "cars",
		"User":        user,
	})
}

func ShowAgreement(c *fiber.Ctx) error {
	carID := c.Params("id")
	user := c.Locals("user")

	data, err := database.GetSaleAgreementData(config.GetDB(), carID)
	if err != nil {
		return c.Status(404).Render("cars", fiber.Map{
			"Title":       "Vehicles",
			"CurrentPage": "cars",
			"User":        user,
			"Error":       "Sale not found",
		})
	}

	car, ok := data["car"].(*models.Car)
	if !ok || car == nil {
		return c.Status(404).Render("cars", fiber.Map{
			"Title":       "Vehicles",
			"CurrentPage": "cars",
			"User":        user,
			"Error":       "Car not found",
		})
	}

	// Extract buyer info
	var buyerName, buyerPhone, buyerEmail, buyerAddress string
	if b, ok := data["buyer"]; ok && b != nil {
		if buyer, ok := b.(*models.Client); ok {
			buyerName = buyer.Name
			buyerPhone = buyer.Phone
			buyerEmail = buyer.Email
			buyerAddress = buyer.Address
		}
	}

	// Extract seller info
	var sellerName, sellerPhone string
	if s, ok := data["seller"]; ok && s != nil {
		if seller, ok := s.(*models.Client); ok {
			sellerName = seller.Name
			sellerPhone = seller.Phone
		}
	}

	downPayment := 0.0
	if dp, ok := data["down_payment"].(float64); ok {
		downPayment = dp
	}

	// Extract & pre-format installments for the template
	rawInstallments := []map[string]interface{}{}
	if instList, ok := data["installments"]; ok && instList != nil {
		if insts, ok := instList.([]map[string]interface{}); ok {
			rawInstallments = insts
		}
	}

	// Build pre-formatted installments for the template
	type FormattedInstallment struct {
		Amount string
		DueDate string
	}
	var formattedInstallments []FormattedInstallment
	var totalInstallments float64
	for _, inst := range rawInstallments {
		amt := 0.0
		if a, ok := inst["amount"].(float64); ok {
			amt = a
		}
		totalInstallments += amt

		dueDateStr := "—"
		if dl, ok := inst["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			dueDateStr = dl.Format("January 2, 2006")
		}

		formattedInstallments = append(formattedInstallments, FormattedInstallment{
			Amount:  formatNum(amt),
			DueDate: dueDateStr,
		})
	}

	// Calculate balance
	price := car.Price
	balance := price - downPayment

	// Find overall payment deadline (last installment's deadline)
	deadlineStr := ""
	if len(rawInstallments) > 0 {
		if dl, ok := rawInstallments[len(rawInstallments)-1]["payment_deadline"].(time.Time); ok && !dl.IsZero() {
			deadlineStr = dl.Format("January 2, 2006")
		}
	}

	// The agreement is a complete standalone document - it carries its own <html>, <head>,
	// <title> and print stylesheet - so it must NOT be wrapped in the application shell. The
	// layout has to be passed as Render's third argument; passing it as a "layout" key inside
	// the data map (as this call did) is just an unused template variable, so the app-wide
	// ViewsLayout ("layouts/main") applied anyway. That produced two <title> elements (the tab
	// read "Sale Agreement - MMS Motors - MMS Motors"), leaked the agreement's own body padding
	// onto the shell, printed the shell's opaque 224px sidebar and fixed header onto the legal
	// contract, and - because the shell's scrolling <main> clips its content - truncated the
	// printed contract to a single page, losing the terms, the signature block and every witness
	// block, leaving a contract that could not be signed. Rendering with the repository's empty
	// layout suppresses the global layout for this response only.
	return c.Render("cars/agreement", fiber.Map{
		"Title":                      "Sale Agreement - MMS Motors",
		"CurrentPage":                "cars",
		"User":                       user,
		"Car":                        car,
		"BuyerName":                  buyerName,
		"BuyerPhone":                 buyerPhone,
		"BuyerEmail":                 buyerEmail,
		"BuyerAddress":               buyerAddress,
		"SellerName":                 sellerName,
		"SellerPhone":                sellerPhone,
		"SalePriceFormatted":         formatNum(price),
		"DownPaymentFormatted":       formatNum(downPayment),
		"BalanceFormatted":           formatNum(balance),
		"TotalInstallmentsFormatted": formatNum(totalInstallments),
		"PaymentDeadline":            deadlineStr,
		"SaleDate":                   time.Now().Format("January 2, 2006"),
		"GeneratedDate":              time.Now().Format("January 2, 2006 15:04 MST"),
		"Installments":               formattedInstallments,
	}, "layouts/empty")
}

func formatNum(n float64) string {
	if n == 0 {
		return "0"
	}
	intPart := int(n)
	s := fmt.Sprintf("%d", intPart)
	result := ""
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			result += ","
		}
		result += string(c)
	}
	return result
}
