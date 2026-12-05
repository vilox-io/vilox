package ios

import (
	"errors"
	"os"
)

// The process inventory above is the ownership evidence. The installed
// executable must still name a regular file, never a directory or device.
func simulatorWebKitExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("invalid iOS simulator WebKit executable identity")
	}
	return nil
}
