//go:build windows

package trust

import (
	"fmt"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/osfile"
)

// private refuses a trust list another account could have written, as the POSIX mode check does:
// the list, and the directory holding it (whoever may add or delete a file there may replace it),
// must belong to this user, the Administrators or SYSTEM and grant no one else a write right. A
// home outside the user's profile inherits Authenticated Users: Modify from C:\ unless jk made its
// state directory (which it makes owner-only).
func private(_ os.FileInfo, file string) error {
	for _, p := range []string{file, filepath.Dir(file)} {
		if err := osfile.OpenToOthers(p, osfile.WriteAccess); err != nil {
			return fmt.Errorf("%v; jk trusts nothing from %s: %s", err, file, osfile.OwnerOnlyAdvice(p))
		}
	}
	return nil
}
