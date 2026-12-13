// Package store keeps the orders in memory.
package store

import (
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Status is where an order is in its life.
type Status string

const (
	Open      Status = "open"
	Cancelled Status = "cancelled"
)

// ErrNotFound is returned for an order that does not exist.
var ErrNotFound = errors.New("order not found")

// ErrCancelled is returned when an order that is already cancelled is cancelled again.
var ErrCancelled = errors.New("order already cancelled")

// Item is one line of an order.
type Item struct {
	SKU       string
	Qty       int
	UnitCents int64
}

// Order is a customer's order.
type Order struct {
	ID          string
	Customer    string
	Items       []Item
	Status      Status
	CreatedAt   time.Time
	CancelledAt *time.Time
}

// TotalCents is the order's total: every item's quantity times its unit price.
func (o Order) TotalCents() int64 {
	var sum int64
	for _, it := range o.Items {
		sum += int64(it.Qty) * it.UnitCents
	}
	return sum
}

// Store holds orders by id.
type Store struct {
	mu     sync.Mutex
	next   int
	orders map[string]*Order
	now    func() time.Time
}

// New returns an empty store whose clock is now.
func New(now func() time.Time) *Store {
	return &Store{orders: map[string]*Order{}, now: now}
}

// Create adds an order and returns it.
func (s *Store) Create(customer string, items []Item) Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	o := &Order{ID: strconv.Itoa(s.next), Customer: customer, Items: items, Status: Open, CreatedAt: s.now()}
	s.orders[o.ID] = o
	return *o
}

// Get returns one order.
func (s *Store) Get(id string) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[id]
	if !ok {
		return Order{}, ErrNotFound
	}
	return *o, nil
}

// List returns every order, oldest first.
func (s *Store) List() []Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Order, 0, len(s.orders))
	for _, o := range s.orders {
		out = append(out, *o)
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := strconv.Atoi(out[i].ID)
		b, _ := strconv.Atoi(out[j].ID)
		return a < b
	})
	return out
}

// Cancel marks an open order cancelled and returns it.
func (s *Store) Cancel(id string) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[id]
	if !ok {
		return Order{}, ErrNotFound
	}
	if o.Status == Cancelled {
		return Order{}, ErrCancelled
	}
	at := s.now()
	o.Status = Cancelled
	o.CancelledAt = &at
	return *o, nil
}
