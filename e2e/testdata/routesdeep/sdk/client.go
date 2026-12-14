package sdk

import (
	"net/http"
	"net/url"
)

// Client is the API's Go client.
type Client struct {
	addr   string
	client *http.Client
}

func (c *Client) get(rawURL string) error { return c.do(rawURL, http.MethodGet) }

func (c *Client) delete(rawURL string) error { return c.do(rawURL, http.MethodDelete) }

func (c *Client) do(rawURL, method string) error {
	uri, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, uri.String(), nil)
	if err != nil {
		return err
	}
	_, err = c.client.Do(req)
	return err
}
