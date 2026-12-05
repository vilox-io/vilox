package bilibili

import (
	"os"
	"path/filepath"
)

// configPath is owned by the plugin; Engine writes the declared settings into
// this same file through the plugin's manifest.
func configPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".vilox", "bilibili", "config.json"), nil
}
