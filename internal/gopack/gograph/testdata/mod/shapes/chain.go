package shapes

// Link is a chain whose methods use themselves: through the receiver, through another value of
// the type, and from a closure in the body.
type Link struct{ next *Link }

func (l *Link) Depth(n int) int {
	if n <= 0 || l.next == nil {
		return 0
	}
	later := func() int { return l.Depth(n - 2) }
	return l.next.Depth(n-1) + l.Depth(n-1) + later()
}

// Count calls itself.
func Count(n int) int {
	if n <= 0 {
		return 0
	}
	return 1 + Count(n-1)
}
