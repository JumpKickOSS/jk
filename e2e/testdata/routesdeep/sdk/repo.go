package sdk

import "fmt"

const (
	pathRepo     = "%s/api/repos/%d"
	pathRepoCron = "%s/api/repos/%d/cron/%d"
)

// Repo reads a repository.
func (c *Client) Repo(id int64) error {
	uri := fmt.Sprintf(pathRepo, c.addr, id)
	return c.get(uri)
}

// CronDelete deletes a cron job of a repository.
func (c *Client) CronDelete(repo, cron int64) error {
	return c.delete(fmt.Sprintf(pathRepoCron, c.addr, repo, cron))
}
