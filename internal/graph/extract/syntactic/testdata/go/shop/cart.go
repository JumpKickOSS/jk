// Package shop sells things.
package shop

import (
	"fmt"
	str "strings"
)

// Cart holds items. It is not safe for concurrent use.
type Cart struct {
	base
	Items []Item
	owner string
}

// Pricer prices a thing.
type Pricer interface {
	Price() int
	fmt.Stringer
}

// Limit is the most items a cart holds.
const Limit = 10

var defaultCart = NewCart("anon")

// NewCart returns an empty cart.
func NewCart(owner string) *Cart {
	return &Cart{owner: owner}
}

// Add puts it in the cart.
func (c *Cart) Add(it Item) error {
	if len(c.Items) >= Limit {
		return fmt.Errorf("full: %s", str.ToUpper(c.owner))
	}
	c.Items = append(c.Items, it)
	return nil
}

// Total sums the prices.
func (c *Cart) Total() int {
	sum := 0
	for _, it := range c.Items {
		sum += it.Price()
	}
	n := Item{Name: "x"}
	sum += n.Price() + helper(sum)
	return sum
}

func helper(x int) int {
	if x > 0 {
		x := x + 1
		return x
	}
	return x
}
