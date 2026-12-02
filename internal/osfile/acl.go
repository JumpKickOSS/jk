package osfile

import "fmt"

// OpenError is [OpenToOthers]'s refusal.
type OpenError struct {
	Path      string
	Principal string // Windows: "DOMAIN\name (S-1-…)", or the SID alone; POSIX: "uid N" or the mode
	Owner     bool   // the principal owns Path; otherwise its mode or ACL grants the access
}

func (e *OpenError) Error() string {
	if e.Owner {
		return fmt.Sprintf("%s belongs to %s, not to you, the Administrators or SYSTEM", e.Path, e.Principal)
	}
	return fmt.Sprintf("%s grants %s access", e.Path, e.Principal)
}
