package shapes_test

import (
	"fmt"

	"example.com/geo/shapes"
)

func ExampleTotal() {
	total, _ := shapes.Total(shapes.Square{Side: 2})
	fmt.Println(total)
	// Output: 4
}
