package main

import (
	"fmt"

	"example.com/geo/shapes"
)

func main() {
	sq := shapes.Square{Side: 3}
	names := shapes.Map([]shapes.Shape{sq, shapes.NewCircle("c", 2)}, shapes.Shape.Name)
	fmt.Println(names, sq.Area())
}
