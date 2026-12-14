package intake

import (
	"errors"
	"strings"
	"testing"
)

func TestValidTopic(t *testing.T) {
	for topic, want := range map[string]bool{
		"orders.created": true, "orders": true, "billing.invoice_paid": true,
		"": false, "orders.": false, ".orders": false, "Orders.created": false, "orders.created!": false,
	} {
		if got := ValidTopic(topic); got != want {
			t.Errorf("ValidTopic(%q) = %v, want %v", topic, got, want)
		}
	}
}

func TestDecode(t *testing.T) {
	e, err := Decode([]byte(`{"id":"e1","topic":"orders.created","payload":{"order":7}}`))
	if err != nil || e.ID != "e1" || string(e.Payload) != `{"order":7}` {
		t.Fatalf("Decode: %+v, %v", e, err)
	}
	for _, body := range []string{`{`, `{"topic":"orders.created","payload":1}`, `{"id":"e","topic":"x..y","payload":1}`, `{"id":"e","topic":"a"}`} {
		if _, err := Decode([]byte(body)); !errors.Is(err, ErrInvalid) {
			t.Errorf("Decode(%s): %v, want ErrInvalid", body, err)
		}
	}
}

func TestPayloadLimit(t *testing.T) {
	big := `"` + strings.Repeat("x", MaxPayload) + `"`
	if err := Validate(Event{ID: "e", Topic: "a", Payload: []byte(big)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a payload over the limit: %v", err)
	}
}
