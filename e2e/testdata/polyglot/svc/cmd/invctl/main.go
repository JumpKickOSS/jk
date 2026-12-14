// Command invctl lists, shows and reserves items through the inventory API.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: invctl list | show SKU | reserve SKU")
		os.Exit(2)
	}
	base := os.Getenv("INV_API_URL")
	client := &http.Client{}
	var out any
	var err error
	switch os.Args[1] {
	case "list":
		err = call(client, http.MethodGet, base+"/api/items", &out)
	case "show":
		err = call(client, http.MethodGet, base+"/api/items/"+os.Args[2], &out)
	case "reserve":
		err = call(client, http.MethodPost, base+"/api/items/"+os.Args[2]+"/reserve", nil)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(out)
}

// call makes one request and decodes its JSON answer into into.
func call(client *http.Client, method, url string, into any) error {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s", method, url, res.Status)
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(into)
}
