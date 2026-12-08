//go:build windows

package cloud

// openNoFollow is a no-op on Windows (no O_NOFOLLOW); the export walk still skips
// symlinks via the DirEntry type check and the regular-file check after Stat.
const openNoFollow = 0
