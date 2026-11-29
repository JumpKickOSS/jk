//go:build !linux && !darwin

package cas

import "errors"

// cloneFile is not implemented here: Windows block cloning (ReFS, FSCTL_DUPLICATE_EXTENTS_TO_FILE)
// is left for later, so the caller copies.
func cloneFile(src, dst string) error { return errors.ErrUnsupported }
