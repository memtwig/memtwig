//go:build !windows

package cloud

import "syscall"

// openNoFollow makes os.OpenFile refuse to follow a final-component symlink (ELOOP).
const openNoFollow = syscall.O_NOFOLLOW
