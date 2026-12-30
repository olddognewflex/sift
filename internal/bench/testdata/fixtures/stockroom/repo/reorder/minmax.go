package reorder

// MinMax tops a SKU up to Max once its free stock falls below Min. It is
// the policy the server runs with.
type MinMax struct {
	Min int
	Max int
}

// Quantity implements Policy.
func (m MinMax) Quantity(free int) int {
	if free >= m.Min {
		return 0
	}
	return m.Max - free
}
