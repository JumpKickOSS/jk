package main

import (
	"net/http/httptest"
	"testing"
)

func TestCreateOrder(t *testing.T) {
	w := httptest.NewRecorder()
	createOrder(w, httptest.NewRequest("POST", "/api/orders", nil))
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
}
