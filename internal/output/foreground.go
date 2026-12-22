package output

import (
	"os"

	"golang.org/x/sys/unix"
)

// inForeground reports whether ghm may take over the terminal f. In the
// background, as with `ghm wait ci &`, the kernel stops whoever tries.
func inForeground(f *os.File) bool {
	group, err := unix.IoctlGetInt(int(f.Fd()), unix.TIOCGPGRP)
	return err != nil || group == unix.Getpgrp()
}
