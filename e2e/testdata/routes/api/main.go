// Command api serves the shop's orders.
package main

import (
	"fmt"
	"net/http"
	"os"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/orders/{id}", showOrder)
	mux.HandleFunc("POST /api/orders", createOrder)
	_ = http.ListenAndServe(os.Getenv("API_ADDR"), mux)
}

func showOrder(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, r.PathValue("id")) }

func createOrder(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) }
