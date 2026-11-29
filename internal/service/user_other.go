//go:build !windows

package service

// CurrentUser is the account a Task Scheduler task names; no manager here needs one.
func CurrentUser() string { return "" }
