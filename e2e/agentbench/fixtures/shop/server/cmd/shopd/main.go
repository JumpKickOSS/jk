// Command shopd serves the orders API.
package main

import (
	"log"
	"net/http"
	"time"

	"example.com/shop/server/internal/api"
	"example.com/shop/server/internal/config"
	"example.com/shop/server/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{
		Addr:         cfg.Addr,
		Handler:      http.TimeoutHandler(api.Handler(store.New(time.Now), cfg.Currency), cfg.RequestTimeout, "timeout\n"),
		ReadTimeout:  cfg.RequestTimeout,
		WriteTimeout: cfg.RequestTimeout + time.Second,
	}
	log.Printf("shopd listening on %s", cfg.Addr)
	log.Fatal(srv.ListenAndServe())
}
