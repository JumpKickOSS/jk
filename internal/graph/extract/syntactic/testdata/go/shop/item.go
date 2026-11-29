package shop

// Item is one product.
type Item struct {
	Name  string
	Cents int
}

// Price is the item's price in cents.
func (i Item) Price() int { return i.Cents }

type base struct{ id string }

// ID is the cart's id.
func (b *base) ID() string { return b.id }
