package main

import "os"

func commitNewFile(parent *os.Root, directory *os.File, temporary, target string) error {
	// Link publishes this complete inode only if the destination is absent.
	// The caller separately confirms/removes its temporary name after commit.
	return parent.Link(temporary, target)
}
