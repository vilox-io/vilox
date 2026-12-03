package ios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
)

const maxWebKitExecutable = 512 << 20

// Bind the exact installed executable's digest to one unchanged open file and
// pathname. Relay application labels are not derived from Mach-O entitlements.
func simulatorWebKitExecutable(ctx context.Context, path string, architectures []string) (string, error) {
	invalid := errors.New("invalid iOS simulator WebKit executable identity")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > maxWebKitExecutable || len(architectures) == 0 {
		return "", invalid
	}
	file, err := os.Open(path)
	if err != nil {
		return "", invalid
	}
	defer file.Close()
	stop := context.AfterFunc(ctx, func() { _ = file.Close() })
	defer stop()
	opened, err := file.Stat()
	if err != nil || !sameWebKitExecutable(before, opened) {
		return "", invalid
	}
	reader := io.NewSectionReader(file, 0, opened.Size())
	hash := sha256.New()
	if _, err = io.Copy(hash, reader); err != nil {
		return "", invalid
	}
	digest := hash.Sum(nil)
	if err := validateSimulatorWebKitExecutable(reader, opened.Size(), architectures); err != nil {
		return "", invalid
	}
	// Bind the executable facts and digest to one unchanged open file and pathname.
	// A changed executable must invalidate the previous browser owner.
	hash.Reset()
	if _, err = io.Copy(hash, io.NewSectionReader(file, 0, opened.Size())); err != nil || !bytes.Equal(digest, hash.Sum(nil)) {
		return "", invalid
	}
	after, err := file.Stat()
	current, pathErr := os.Lstat(path)
	if err != nil || pathErr != nil || !sameWebKitExecutable(opened, after) || !sameWebKitExecutable(opened, current) {
		return "", invalid
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest), nil
}

func sameWebKitExecutable(a, b os.FileInfo) bool {
	return a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func machoPlatform(file *macho.File, kind string) (string, error) {
	expected := uint32(2)
	if kind == "simulator" {
		expected = 7
	} else if kind != "physical" {
		return "", errors.New("IOS_TARGET_KIND_REQUIRED")
	}
	platformFound := false
	for _, load := range file.Loads {
		raw := load.Raw()
		if len(raw) < 8 {
			return "", errors.New("IOS_MACHO_LOAD_INVALID")
		}
		if file.ByteOrder.Uint32(raw[:4]) == 0x32 {
			if len(raw) < 24 || platformFound || file.ByteOrder.Uint32(raw[8:12]) != expected {
				return "", errors.New("IOS_ARTIFACT_PLATFORM_MISMATCH")
			}
			platformFound = true
		}
	}
	if !platformFound {
		return "", errors.New("IOS_MACHO_PLATFORM_REQUIRED")
	}
	return machoArchitecture(file)
}

func machoArchitecture(file *macho.File) (string, error) {
	switch file.Cpu {
	case macho.CpuArm64:
		if file.SubCpu&0x00ffffff == 2 {
			return "arm64e", nil
		}
		if file.SubCpu&0x00ffffff <= 1 {
			return "arm64", nil
		}
		return "", errors.New("IOS_MACHO_ABI_UNSUPPORTED")
	case macho.CpuAmd64:
		return "x86_64", nil
	default:
		return "", errors.New("IOS_MACHO_ABI_UNSUPPORTED")
	}
}

func validateSimulatorWebKitExecutable(reader io.ReaderAt, size int64, architectures []string) error {
	invalid := errors.New("IOS_SIMULATOR_MACHO_INVALID")
	if err := boundedSimulatorMachO(reader, size); err != nil {
		return invalid
	}
	images := []*macho.File{}
	fat, err := macho.NewFatFile(reader)
	if err == nil {
		defer fat.Close()
		for _, arch := range fat.Arches {
			if arch.Cpu != arch.File.Cpu || arch.SubCpu != arch.File.SubCpu || uint64(arch.Offset)+uint64(arch.Size) > uint64(size) {
				return invalid
			}
			images = append(images, arch.File)
		}
	} else {
		if !errors.Is(err, macho.ErrNotFat) {
			return invalid
		}
		thin, err := macho.NewFile(reader)
		if err != nil {
			return invalid
		}
		defer thin.Close()
		images = append(images, thin)
	}
	matched := false
	for _, image := range images {
		abi, err := machoPlatform(image, "simulator")
		if err != nil || image.Type != macho.TypeExec {
			return invalid
		}
		matches := false
		for _, architecture := range architectures {
			matches = matches || abi == architecture
		}
		if !matches {
			continue
		}
		matched = true
	}
	if !matched {
		return invalid
	}
	return nil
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
