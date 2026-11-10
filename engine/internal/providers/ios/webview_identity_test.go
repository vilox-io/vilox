package ios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"howett.net/plist"
)

func simulatorIdentityPlist(t *testing.T, identity any) []byte {
	t.Helper()
	raw, err := plist.Marshal(map[string]any{"application-identifier": identity}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// This is a real Mach-O section/load-command fixture, not an alternate identity
// parser. Offsets, sizes and XML bytes are consumed by the production reader.
func simulatorIdentityImage(raw []byte, sections int) []byte {
	commands := 24 + 72 + 80*sections
	start := 32 + commands
	image := make([]byte, start+len(raw))
	put := func(offset int, value uint32) { binary.LittleEndian.PutUint32(image[offset:], value) }
	for i, value := range []uint32{macho.Magic64, uint32(macho.CpuArm64), 0, uint32(macho.TypeExec), 2, uint32(commands), 0, 0, 0x32, 24, 7, 17 << 16, 27 << 16, 0} {
		put(i*4, value)
	}
	segment := 56
	put(segment, 0x19)
	put(segment+4, uint32(72+80*sections))
	copy(image[segment+8:], "__TEXT")
	binary.LittleEndian.PutUint64(image[segment+24:], 0x100000000)
	binary.LittleEndian.PutUint64(image[segment+32:], uint64(len(image)))
	binary.LittleEndian.PutUint64(image[segment+48:], uint64(len(image)))
	put(segment+56, 5)
	put(segment+60, 5)
	put(segment+64, uint32(sections))
	for i := range sections {
		offset := segment + 72 + i*80
		copy(image[offset:], "__entitlements")
		copy(image[offset+16:], "__TEXT")
		binary.LittleEndian.PutUint64(image[offset+32:], 0x100000000+uint64(start))
		binary.LittleEndian.PutUint64(image[offset+40:], uint64(len(raw)))
		put(offset+48, uint32(start))
	}
	copy(image[start:], raw)
	return image
}

func simulatorIdentityFat(images ...[]byte) []byte {
	size := 8 + 20*len(images)
	for _, image := range images {
		size += len(image)
	}
	raw := make([]byte, size)
	binary.BigEndian.PutUint32(raw, macho.MagicFat)
	binary.BigEndian.PutUint32(raw[4:], uint32(len(images)))
	offset := 8 + 20*len(images)
	for index, image := range images {
		arch := raw[8+20*index:]
		binary.BigEndian.PutUint32(arch, binary.LittleEndian.Uint32(image[4:]))
		binary.BigEndian.PutUint32(arch[4:], binary.LittleEndian.Uint32(image[8:]))
		binary.BigEndian.PutUint32(arch[8:], uint32(offset))
		binary.BigEndian.PutUint32(arch[12:], uint32(len(image)))
		copy(raw[offset:], image)
		offset += len(image)
	}
	return raw
}

func TestSimulatorWebKitIdentityBoundsMachOHeadersBeforeParsing(t *testing.T) {
	arm := simulatorIdentityImage(simulatorIdentityPlist(t, "IT.dev.vilox.demo"), 1)
	x86 := bytes.Clone(arm)
	binary.LittleEndian.PutUint32(x86[4:], uint32(macho.CpuAmd64))
	fat := simulatorIdentityFat(arm, x86)
	for _, architectures := range [][]string{{"arm64"}, {"x86_64"}, {"arm64", "x86_64"}} {
		identity, err := simulatorEntitlementIdentity(bytes.NewReader(fat), int64(len(fat)), architectures)
		if err != nil || identity != "IT.dev.vilox.demo" {
			t.Fatal("valid universal Simulator image rejected", architectures, identity, err)
		}
	}
	for _, test := range []struct {
		name string
		raw  []byte
	}{
		{"unbounded-command-bytes", func() []byte { r := bytes.Clone(arm); binary.LittleEndian.PutUint32(r[20:], ^uint32(0)); return r }()},
		{"unbounded-command-count", func() []byte { r := bytes.Clone(arm); binary.LittleEndian.PutUint32(r[16:], ^uint32(0)); return r }()},
		{"unbounded-fat-count", func() []byte { r := bytes.Clone(fat); binary.BigEndian.PutUint32(r[4:], ^uint32(0)); return r }()},
		{"slice-overlaps-header", func() []byte { r := bytes.Clone(fat); binary.BigEndian.PutUint32(r[16:], 8); return r }()},
		{"slice-outside-file", func() []byte { r := bytes.Clone(fat); binary.BigEndian.PutUint32(r[20:], ^uint32(0)); return r }()},
		{"overlapping-slices", func() []byte { r := bytes.Clone(fat); copy(r[36:40], r[16:20]); return r }()},
		{"duplicate-cpu", simulatorIdentityFat(arm, arm)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := simulatorEntitlementIdentity(bytes.NewReader(test.raw), int64(len(test.raw)), []string{"arm64"}); err == nil {
				t.Fatal("unbounded or ambiguous image parsed")
			}
		})
	}
}

func TestSimulatorWebKitIdentityReadsActualSectionAndDigest(t *testing.T) {
	raw := simulatorIdentityImage(simulatorIdentityPlist(t, "IT.dev.vilox.demo"), 1)
	path := filepath.Join(t.TempDir(), "Demo")
	if err := os.WriteFile(path, raw, 0700); err != nil {
		t.Fatal(err)
	}
	identity, digest, err := simulatorWebKitIdentity(context.Background(), path, []string{"arm64"}, "dev.vilox.demo")
	expected := sha256.Sum256(raw)
	if err != nil || identity != "IT.dev.vilox.demo" || digest != hex.EncodeToString(expected[:]) {
		t.Fatal(identity, digest, err)
	}
	// Same pathname, architecture and entitlement are insufficient when the
	// executable changes. Its proof digest must change too.
	raw[24] ^= 1
	if err := os.WriteFile(path, raw, 0700); err != nil {
		t.Fatal(err)
	}
	_, changed, err := simulatorWebKitIdentity(context.Background(), path, []string{"arm64"}, "dev.vilox.demo")
	if err != nil || changed == digest {
		t.Fatal("changed executable retained its owner proof", changed, err)
	}
}

func TestSimulatorWebKitIdentityRejectsUnprovedFilesAndSections(t *testing.T) {
	valid := simulatorIdentityPlist(t, "IT.dev.vilox.demo")
	for _, test := range []struct {
		name          string
		raw           []byte
		architectures []string
		alter         func([]byte)
	}{
		{name: "duplicate-section", raw: simulatorIdentityImage(valid, 2)},
		{name: "wrong-architecture", architectures: []string{"x86_64"}},
		{name: "unknown-architecture", architectures: []string{}},
		{name: "physical-platform", alter: func(raw []byte) { binary.LittleEndian.PutUint32(raw[40:], 2) }},
		{name: "section-outside-file", alter: func(raw []byte) { binary.LittleEndian.PutUint32(raw[176:], uint32(len(raw)+1)) }},
		{name: "section-overlaps-commands", alter: func(raw []byte) { binary.LittleEndian.PutUint32(raw[176:], 32) }},
		{name: "section-outside-segment", alter: func(raw []byte) { binary.LittleEndian.PutUint64(raw[104:], 32) }},
		{name: "zero-fill-section", alter: func(raw []byte) { binary.LittleEndian.PutUint32(raw[192:], 1) }},
		{name: "oversized-section", raw: simulatorIdentityImage(make([]byte, maxSimulatorEntitlements+1), 1)},
		{name: "missing-identity", raw: simulatorIdentityImage([]byte(`<plist version="1.0"><dict/></plist>`), 1)},
		{name: "non-string-identity", raw: simulatorIdentityImage(simulatorIdentityPlist(t, true), 1)},
		{name: "invalid-identity", raw: simulatorIdentityImage(simulatorIdentityPlist(t, " IT.dev.vilox.demo"), 1)},
		{name: "duplicate-identity", raw: simulatorIdentityImage([]byte(`<plist version="1.0"><dict><key>application-identifier</key><string>IT.dev.vilox.demo</string><key>application-identifier</key><string>other.app</string></dict></plist>`), 1)},
		{name: "truncated-macho", raw: []byte{0xcf, 0xfa, 0xed, 0xfe}},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := test.raw
			if raw == nil {
				raw = simulatorIdentityImage(valid, 1)
			}
			if test.alter != nil {
				test.alter(raw)
			}
			architectures := test.architectures
			if architectures == nil {
				architectures = []string{"arm64"}
			}
			path := filepath.Join(t.TempDir(), "Demo")
			if err := os.WriteFile(path, raw, 0700); err != nil {
				t.Fatal(err)
			}
			if identity, digest, err := simulatorWebKitIdentity(context.Background(), path, architectures, "dev.vilox.demo"); err == nil || identity != "" || digest != "" {
				t.Fatal("unproved identity admitted", identity, digest, err)
			}
		})
	}
	t.Run("symbolic-link", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "Demo")
		if err := os.WriteFile(path, simulatorIdentityImage(valid, 1), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, path+"-link"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := simulatorWebKitIdentity(context.Background(), path+"-link", []string{"arm64"}, "dev.vilox.demo"); err == nil {
			t.Fatal("symlink replaced exact executable identity")
		}
	})
	t.Run("oversized-executable", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "Demo")
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(maxWebKitExecutable + 1); err != nil {
			file.Close()
			t.Fatal(err)
		}
		file.Close()
		if _, _, err := simulatorWebKitIdentity(context.Background(), path, []string{"arm64"}, "dev.vilox.demo"); err == nil {
			t.Fatal("unbounded executable read admitted")
		}
	})
}

func TestSimulatorWebKitIdentityReadsSDKProducedMachO(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("actual iOS Simulator linker fixture requires Apple SDK")
	}
	root := t.TempDir()
	source, entitlements, executable := filepath.Join(root, "main.c"), filepath.Join(root, "simulator.plist"), filepath.Join(root, "Demo")
	if err := os.WriteFile(source, []byte("int main(void) { return 0; }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entitlements, simulatorIdentityPlist(t, "IT.dev.vilox.demo"), 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("xcrun", "--sdk", "iphonesimulator", "clang", "-target", "arm64-apple-ios17.0-simulator", source, "-Wl,-sectcreate,__TEXT,__entitlements,"+entitlements, "-o", executable)
	if raw, err := command.CombinedOutput(); err != nil {
		t.Fatal("SDK fixture compilation failed", err, strings.TrimSpace(string(raw)))
	}
	identity, digest, err := simulatorWebKitIdentity(context.Background(), executable, []string{"arm64"}, "dev.vilox.demo")
	if err != nil || identity != "IT.dev.vilox.demo" || len(digest) != 64 {
		t.Fatal("actual linked Simulator entitlement not resolved", identity, digest, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := simulatorWebKitIdentity(ctx, executable, []string{"arm64"}, "dev.vilox.demo"); err == nil {
		t.Fatal("cancelled identity read admitted an owner")
	}
}
