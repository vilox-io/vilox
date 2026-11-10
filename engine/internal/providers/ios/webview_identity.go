package ios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"os"

	"dev.vilox/engine/internal/webview"
	"howett.net/plist"
)

const maxWebKitExecutable = 512 << 20
const maxSimulatorEntitlements = 64 << 10

// A Simulator executable may carry an application-identifier entitlement. Its
// explicit absence leaves the installed bundle identity; malformed entitlements
// never authorize that identity. A relay prefix is never constructed.
func simulatorWebKitIdentity(ctx context.Context, path string, architectures []string, bundle string) (string, string, error) {
	invalid := errors.New("IOS_WEBVIEW_SIMULATOR_IDENTITY_UNCONFIRMED")
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > maxWebKitExecutable || len(architectures) == 0 || !webview.ValidApp(bundle) {
		return "", "", invalid
	}
	file, err := os.Open(path)
	if err != nil {
		return "", "", invalid
	}
	defer file.Close()
	stop := context.AfterFunc(ctx, func() { _ = file.Close() })
	defer stop()
	opened, err := file.Stat()
	if err != nil || !sameWebKitExecutable(before, opened) {
		return "", "", invalid
	}
	reader := io.NewSectionReader(file, 0, opened.Size())
	hash := sha256.New()
	if _, err = io.Copy(hash, reader); err != nil {
		return "", "", invalid
	}
	digest := hash.Sum(nil)
	identity, err := simulatorEntitlementIdentity(reader, opened.Size(), architectures)
	if err != nil {
		return "", "", invalid
	}
	if identity == "" {
		identity = bundle
	}
	// Bind the parsed facts and digest to one unchanged open file and pathname.
	// A changed executable must invalidate the previous browser owner.
	hash.Reset()
	if _, err = io.Copy(hash, io.NewSectionReader(file, 0, opened.Size())); err != nil || !bytes.Equal(digest, hash.Sum(nil)) {
		return "", "", invalid
	}
	after, err := file.Stat()
	current, pathErr := os.Lstat(path)
	if err != nil || pathErr != nil || !sameWebKitExecutable(opened, after) || !sameWebKitExecutable(opened, current) {
		return "", "", invalid
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	return identity, hex.EncodeToString(digest), nil
}

func sameWebKitExecutable(a, b os.FileInfo) bool {
	return a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Empty with no error proves every matching Simulator image lacks this section.
// Missing and present sections across matching slices are not one identity.
func simulatorEntitlementIdentity(reader io.ReaderAt, size int64, architectures []string) (string, error) {
	invalid := errors.New("IOS_SIMULATOR_ENTITLEMENTS_INVALID")
	if err := boundedSimulatorMachO(reader, size); err != nil {
		return "", invalid
	}
	type image struct {
		file *macho.File
		size uint64
	}
	images := []image{}
	fat, err := macho.NewFatFile(reader)
	if err == nil {
		defer fat.Close()
		for _, arch := range fat.Arches {
			if arch.Cpu != arch.File.Cpu || arch.SubCpu != arch.File.SubCpu || uint64(arch.Offset)+uint64(arch.Size) > uint64(size) {
				return "", invalid
			}
			images = append(images, image{arch.File, uint64(arch.Size)})
		}
	} else {
		if !errors.Is(err, macho.ErrNotFat) {
			return "", invalid
		}
		thin, err := macho.NewFile(reader)
		if err != nil {
			return "", invalid
		}
		defer thin.Close()
		images = append(images, image{thin, uint64(size)})
	}
	identity := ""
	matched, absent := false, false
	for _, image := range images {
		abi, err := machoPlatform(image.file, "simulator")
		if err != nil || image.file.Type != macho.TypeExec {
			return "", invalid
		}
		matches := false
		for _, architecture := range architectures {
			matches = matches || abi == architecture
		}
		if !matches {
			continue
		}
		matched = true
		var section *macho.Section
		for _, candidate := range image.file.Sections {
			if candidate.Name == "__entitlements" {
				if section != nil || candidate.Seg != "__TEXT" {
					return "", invalid
				}
				section = candidate
			}
		}
		text := image.file.Segment("__TEXT")
		if text == nil || text.Filesz == 0 || text.Offset > image.size || text.Filesz > image.size-text.Offset {
			return "", invalid
		}
		if section == nil {
			if identity != "" {
				return "", invalid
			}
			absent = true
			continue
		}
		if absent || section.Size == 0 || section.Size > maxSimulatorEntitlements || section.Flags&0xff != 0 ||
			uint64(section.Offset) < 32+uint64(image.file.Cmdsz) || uint64(section.Offset) > image.size || section.Size > image.size-uint64(section.Offset) ||
			uint64(section.Offset) < text.Offset || uint64(section.Offset)-text.Offset > text.Filesz || section.Size > text.Filesz-(uint64(section.Offset)-text.Offset) ||
			section.Addr < text.Addr || section.Addr-text.Addr != uint64(section.Offset)-text.Offset {
			return "", invalid
		}
		raw, err := section.Data()
		if err != nil {
			return "", invalid
		}
		value, err := simulatorApplicationIdentifier(raw)
		if err != nil || identity != "" && identity != value {
			return "", invalid
		}
		identity = value
	}
	if !matched {
		return "", invalid
	}
	return identity, nil
}

// debug/macho allocates its command and architecture tables from header sizes.
// Prove those sizes against the bounded file before handing it to the parser.
func boundedSimulatorMachO(reader io.ReaderAt, size int64) error {
	invalid := errors.New("IOS_SIMULATOR_MACHO_RANGE_INVALID")
	var header [32]byte
	if size < int64(len(header)) {
		return invalid
	}
	if _, err := reader.ReadAt(header[:], 0); err != nil {
		return invalid
	}
	if binary.BigEndian.Uint32(header[:4]) != macho.MagicFat {
		var order binary.ByteOrder
		switch {
		case binary.LittleEndian.Uint32(header[:4]) == macho.Magic64:
			order = binary.LittleEndian
		case binary.BigEndian.Uint32(header[:4]) == macho.Magic64:
			order = binary.BigEndian
		default:
			return invalid
		}
		commands, bytes := uint64(order.Uint32(header[16:20])), uint64(order.Uint32(header[20:24]))
		if bytes > uint64(size)-32 || commands > bytes/8 {
			return invalid
		}
		return nil
	}
	count := uint64(binary.BigEndian.Uint32(header[4:8]))
	// iOS supports a small fixed set of CPU profiles; this bound also prevents
	// a hostile fat header from allocating a file-sized architecture registry.
	if count == 0 || count > 64 || count > (uint64(size)-8)/20 {
		return invalid
	}
	tableEnd := 8 + count*20
	type span struct{ start, end uint64 }
	spans := []span{{0, tableEnd}}
	seen := map[uint64]bool{}
	for index := uint64(0); index < count; index++ {
		var arch [20]byte
		if _, err := reader.ReadAt(arch[:], int64(8+index*20)); err != nil {
			return invalid
		}
		cpu := binary.BigEndian.Uint64(arch[:8])
		start, length := uint64(binary.BigEndian.Uint32(arch[8:12])), uint64(binary.BigEndian.Uint32(arch[12:16]))
		if seen[cpu] || start > uint64(size) || length > uint64(size)-start || length < 32 {
			return invalid
		}
		seen[cpu] = true
		for _, previous := range spans {
			if start < previous.end && previous.start < start+length {
				return invalid
			}
		}
		spans = append(spans, span{start, start + length})
		// Fat images contain thin slices, never another fat registry.
		var magic [4]byte
		if _, err := reader.ReadAt(magic[:], int64(start)); err != nil || binary.BigEndian.Uint32(magic[:]) == macho.MagicFat {
			return invalid
		}
		if err := boundedSimulatorMachO(io.NewSectionReader(reader, int64(start), int64(length)), int64(length)); err != nil {
			return invalid
		}
	}
	return nil
}

func simulatorApplicationIdentifier(raw []byte) (string, error) {
	invalid := errors.New("IOS_SIMULATOR_ENTITLEMENTS_INVALID")
	if len(raw) == 0 || len(raw) > maxSimulatorEntitlements {
		return "", invalid
	}
	// The observed Xcode Simulator section is an XML plist. Count its root
	// dictionary key before map decoding, which would hide duplicate keys.
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	depth, keys := 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", invalid
		}
		switch element := token.(type) {
		case xml.StartElement:
			depth++
			if depth == 3 && element.Name.Local == "key" {
				var key string
				if decoder.DecodeElement(&key, &element) != nil {
					return "", invalid
				}
				depth--
				if key == "application-identifier" {
					keys++
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	var values map[string]any
	format, err := plist.Unmarshal(raw, &values)
	if err != nil || format != plist.XMLFormat || keys != 1 {
		return "", invalid
	}
	identity, ok := values["application-identifier"].(string)
	if !ok || len(identity) > 255 || !webview.ValidApp(identity) {
		return "", invalid
	}
	return identity, nil
}
