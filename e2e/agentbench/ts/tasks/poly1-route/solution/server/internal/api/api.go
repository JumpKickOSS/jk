// Package api is the orders service's HTTP API.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"example.com/shop/server/internal/store"
)

type itemJSON struct {
	SKU       string `json:"sku"`
	Qty       int    `json:"qty"`
	UnitCents int64  `json:"unit_cents"`
}

type orderJSON struct {
	ID          string     `json:"id"`
	Customer    string     `json:"customer"`
	Items       []itemJSON `json:"items"`
	Status      string     `json:"status"`
	TotalCents  int64      `json:"total_cents"`
	Currency    string     `json:"currency"`
	CreatedAt   time.Time  `json:"created_at"`
	CancelledAt *time.Time `json:"cancelled_at,omitempty"`
}

type createRequest struct {
	Customer string     `json:"customer"`
	Items    []itemJSON `json:"items"`
}

// Handler serves the API over a store, every price in currency.
func Handler(s *store.Store, currency string) http.Handler {
	h := &handler{store: s, currency: currency}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", h.health)
	mux.HandleFunc("GET /api/v2/orders", h.list)
	mux.HandleFunc("POST /api/v2/orders", h.create)
	mux.HandleFunc("GET /api/v2/orders/{id}", h.get)
	mux.HandleFunc("POST /api/v2/orders/{id}/cancel", h.cancel)
	return mux
}

type handler struct {
	store    *store.Store
	currency string
}

func (h *handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handler) list(w http.ResponseWriter, _ *http.Request) {
	orders := h.store.List()
	out := make([]orderJSON, 0, len(orders))
	for _, o := range orders {
		out = append(out, h.toJSON(o))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) get(w http.ResponseWriter, r *http.Request) {
	o, err := h.store.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.toJSON(o))
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if req.Customer == "" || len(req.Items) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "customer and items are required"})
		return
	}
	items := make([]store.Item, 0, len(req.Items))
	for _, it := range req.Items {
		if it.Qty <= 0 || it.UnitCents < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad item " + it.SKU})
			return
		}
		items = append(items, store.Item{SKU: it.SKU, Qty: it.Qty, UnitCents: it.UnitCents})
	}
	writeJSON(w, http.StatusCreated, h.toJSON(h.store.Create(req.Customer, items)))
}

func (h *handler) cancel(w http.ResponseWriter, r *http.Request) {
	o, err := h.store.Cancel(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.toJSON(o))
}

func (h *handler) toJSON(o store.Order) orderJSON {
	items := make([]itemJSON, 0, len(o.Items))
	for _, it := range o.Items {
		items = append(items, itemJSON{SKU: it.SKU, Qty: it.Qty, UnitCents: it.UnitCents})
	}
	return orderJSON{ID: o.ID, Customer: o.Customer, Items: items, Status: string(o.Status),
		TotalCents: o.TotalCents(), Currency: h.currency, CreatedAt: o.CreatedAt, CancelledAt: o.CancelledAt}
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, store.ErrCancelled):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
