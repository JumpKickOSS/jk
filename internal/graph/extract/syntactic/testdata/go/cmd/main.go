package main

import (
	"fmt"

	"example.com/m/shop"
)

func main() {
	var c shop.Cart
	_ = c.Add(shop.Item{Name: "pen"})
	fmt.Println(c.Total(), c.ID())
	d := shop.NewCart("bob")
	_ = d.Total()
}
