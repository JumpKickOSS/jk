package config

import (
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{"defaults", nil, Config{Addr: ":8080", RequestTimeout: 5 * time.Second, Currency: "USD"}, false},
		{"set", map[string]string{"SHOP_ADDR": ":9000", "SHOP_REQUEST_TIMEOUT_MS": "250", "SHOP_CURRENCY": "EUR"},
			Config{Addr: ":9000", RequestTimeout: 250 * time.Millisecond, Currency: "EUR"}, false},
		{"bad timeout", map[string]string{"SHOP_REQUEST_TIMEOUT_MS": "soon"}, Config{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, k := range []string{"SHOP_ADDR", "SHOP_REQUEST_TIMEOUT_MS", "SHOP_CURRENCY"} {
				t.Setenv(k, c.env[k])
			}
			got, err := Load()
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want error %v", err, c.wantErr)
			}
			if got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}
