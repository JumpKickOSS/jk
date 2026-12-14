// Command invd serves the inventory API.
package main

import (
	"encoding/json"
	"log"
	"net/http"

	"example.com/inv/svc/internal/settings"
)

func main() {
	s, err := settings.Load()
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/items", listItems)
	mux.HandleFunc("GET /api/items/{sku}", showItem)
	mux.HandleFunc("POST /api/items/{sku}/reserve", reserveItem)
	log.Fatal(http.ListenAndServe(s.Addr, mux))
}

func listItems(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode([]string{})
}

func showItem(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(map[string]string{"sku": r.PathValue("sku")})
}

func reserveItem(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
