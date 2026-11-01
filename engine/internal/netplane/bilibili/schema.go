package bilibili

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed schemas
var protocolSources embed.FS

// ProtocolSchemas supplies the extension's wire schemas to the existing
// platform compiler. It does not install a registry into the public Engine.
// Callers may replace these snapshots with an explicitly imported descriptor.
func ProtocolSchemas() (map[string]string, []string, error) {
	sources := map[string]string{}
	roots := []string{}
	err := fs.WalkDir(protocolSources, "schemas", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(name, ".proto") {
			return nil
		}
		data, err := protocolSources.ReadFile(name)
		if err != nil {
			return err
		}
		name = strings.TrimPrefix(name, "schemas/")
		sources[name] = string(data)
		roots = append(roots, name)
		return nil
	})
	return sources, roots, err
}
