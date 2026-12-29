// Package reorder suggests what to buy from the current stock levels.
package reorder

import "example.com/stockroom/stock"

// Policy decides how many units to buy for a SKU.
type Policy interface {
	// Quantity returns how many to buy with free units left, 0 for none.
	Quantity(free int) int
}

// Order is a suggested purchase.
type Order struct {
	SKU string `json:"sku"`
	Qty int    `json:"qty"`
}

// Suggest returns an order for every level the policy wants to top up, in
// the order given.
func Suggest(levels []stock.Level, p Policy) []Order {
	out := []Order{}
	for _, l := range levels {
		if q := p.Quantity(l.Free); q > 0 {
			out = append(out, Order{SKU: l.SKU, Qty: q})
		}
	}
	return out
}
