package reorder

import (
	"reflect"
	"testing"

	"example.com/stockroom/stock"
)

// tablePolicy returns a fixed quantity for each free count.
type tablePolicy map[int]int

func (p tablePolicy) Quantity(free int) int { return p[free] }

func TestSuggest(t *testing.T) {
	levels := []stock.Level{{SKU: "A-100", Free: 3}, {SKU: "B-200", Free: 50}, {SKU: "C-300", Free: 0}, {SKU: "D-400", Free: 99}}
	got := Suggest(levels, tablePolicy{3: 97, 0: 100, 99: 1})
	want := []Order{{SKU: "A-100", Qty: 97}, {SKU: "C-300", Qty: 100}, {SKU: "D-400", Qty: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("orders = %v, want %v", got, want)
	}
	if got := Suggest(nil, tablePolicy{}); got == nil || len(got) != 0 {
		t.Errorf("orders without stock = %#v, want an empty list", got)
	}
}
