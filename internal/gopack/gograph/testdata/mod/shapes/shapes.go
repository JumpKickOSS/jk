// Package shapes measures shapes. It is the extractor's fixture.
package shapes

import (
	"fmt"
	"math"
)

// Pi is close enough.
const Pi = math.Pi

// Shape is anything with an area.
type Shape interface {
	Area() float64
	Name() string
}

// Square has equal sides.
type Square struct {
	Side float64
}

// Area of the square.
func (s Square) Area() float64 { return s.Side * s.Side }

// Name of the square.
func (s Square) Name() string { return "square" }

// String formats it.
func (s Square) String() string { return fmt.Sprintf("square(%g)", s.Side) }

// Named carries a name.
type Named struct {
	label string
}

// Name returns the label.
func (n *Named) Name() string { return n.label }

// Circle embeds Named, so its Name is promoted.
type Circle struct {
	Named
	R float64
}

// Area of the circle.
func (c *Circle) Area() float64 { return Pi * c.R * c.R }

// ErrEmpty is returned for no shapes.
type ErrEmpty struct{}

func (ErrEmpty) Error() string { return "no shapes" }

// Default is the unit square.
var Default = Square{Side: 1}

var counter int

// Total adds areas.
func Total(shapes ...Shape) (float64, error) {
	if len(shapes) == 0 {
		return 0, ErrEmpty{}
	}
	counter++
	sum := 0.0
	for _, s := range shapes {
		sum += s.Area()
	}
	return sum, nil
}

// Map applies f to each.
func Map[T, U any](in []T, f func(T) U) []U {
	out := make([]U, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}

// NewCircle makes a circle.
func NewCircle(name string, r float64) *Circle {
	return &Circle{Named: Named{label: name}, R: r}
}
