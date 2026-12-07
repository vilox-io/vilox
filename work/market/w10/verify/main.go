package main

import (
	"fmt"
	"os"

	"dev.vilox/engine/internal/extensions"
)

func main() {
	for _, tc := range [][3]string{
		{"/tmp/vilox-plugins-seed", "vilox-plugins", "plugin"},
		{"/tmp/vilox-assets-seed", "vilox-assets", "resource"},
	} {
		entries, handled, err := extensions.ReadViloxSourceCatalog(tc[0], tc[1], tc[2])
		fmt.Printf("%s handled=%v err=%v entries=%d\n", tc[1], handled, err, len(entries))
		for _, e := range entries {
			fmt.Printf("  %s %s rev=%s\n", e.EntryID, e.Version, e.Revision[:40])
		}
	}
	os.Exit(0)
}
