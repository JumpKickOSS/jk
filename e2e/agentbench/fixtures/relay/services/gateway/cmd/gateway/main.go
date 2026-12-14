// Command gateway accepts events over HTTP and queues them for the dispatcher.
package main

import (
	"io"
	"log"
	"net/http"
	"os"

	"example.com/relay/gateway/internal/intake"
)

func main() {
	addr := os.Getenv("RELAY_GATEWAY_ADDR")
	if addr == "" {
		addr = ":8090"
	}
	http.HandleFunc("POST /events", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, intake.MaxPayload+1024))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		e, err := intake.Decode(body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		log.Printf("accepted %s on %s", e.ID, e.Topic)
		w.WriteHeader(http.StatusAccepted)
	})
	log.Fatal(http.ListenAndServe(addr, nil))
}
