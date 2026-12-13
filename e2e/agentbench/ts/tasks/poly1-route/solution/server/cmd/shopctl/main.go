// Command shopctl talks to a running shopd: shopctl list | show ID | cancel ID.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

type order struct {
	ID         string `json:"id"`
	Customer   string `json:"customer"`
	Status     string `json:"status"`
	TotalCents int64  `json:"total_cents"`
	Currency   string `json:"currency"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "shopctl:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	base := os.Getenv("SHOP_API_URL")
	if base == "" {
		base = "http://localhost:8080"
	}
	timeout := 5 * time.Second
	if v := os.Getenv("SHOP_REQUEST_TIMEOUT_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("SHOP_REQUEST_TIMEOUT_MS: %w", err)
		}
		timeout = time.Duration(ms) * time.Millisecond
	}
	client := &http.Client{Timeout: timeout}
	if len(args) == 0 {
		return fmt.Errorf("usage: shopctl list | show ID | cancel ID")
	}
	switch {
	case args[0] == "list":
		var orders []order
		if err := call(client, http.MethodGet, base+"/api/v2/orders", &orders); err != nil {
			return err
		}
		for _, o := range orders {
			fmt.Fprintf(out, "%s\t%s\t%s\t%d %s\n", o.ID, o.Customer, o.Status, o.TotalCents, o.Currency)
		}
	case args[0] == "show" && len(args) == 2:
		var o order
		if err := call(client, http.MethodGet, base+"/api/v2/orders/"+args[1], &o); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%d %s\n", o.ID, o.Customer, o.Status, o.TotalCents, o.Currency)
	case args[0] == "cancel" && len(args) == 2:
		var o order
		if err := call(client, http.MethodPost, base+"/api/v2/orders/"+args[1]+"/cancel", &o); err != nil {
			return err
		}
		fmt.Fprintf(out, "cancelled %s\n", o.ID)
	default:
		return fmt.Errorf("usage: shopctl list | show ID | cancel ID")
	}
	return nil
}

func call(client *http.Client, method, url string, into any) error {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s %s: %s %s", method, url, resp.Status, body)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}
