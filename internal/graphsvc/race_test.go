//go:build race

package graphsvc

// raceEnabled: the race detector slows parses past the syntactic tier's deadlines.
const raceEnabled = true
