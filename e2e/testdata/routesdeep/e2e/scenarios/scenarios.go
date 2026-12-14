//go:build test

package scenarios

import "example.com/deep/server/router"

// Scenario names the routes a scenario drives.
func Scenario() any { return router.Routes }
