package main

import (
	"io"
	"net/http"
	"os"
)

// cart asks the shop service for a cart.
func cart(id string) (string, error) {
	res, err := http.Get(os.Getenv("SHOP_URL") + "/shop/carts/" + id)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return string(b), err
}
