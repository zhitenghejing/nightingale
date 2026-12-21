// Runs only inside the single-job guest, after dropping to uid/gid 1000.
package main

import (
	"os"

	"github.com/ccfos/nightingale/v6/internal/visiodraw"
)

func main() {
	if os.Getuid() != 1000 || len(os.Args) != 2 {
		os.Exit(2)
	}
	if err := visiodraw.Guest(os.Args[1], "/tmp/out"); err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
}
