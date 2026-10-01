package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

var errProtectedTool = errors.New("protected tool path")

// Private controller input, never a field in the public mutation request.
// Directory descriptors and identities protect aliases as well as literal
// names. This is not an adversarial same-UID namespace compare-and-swap.
type toolProtection struct {
	name      string
	identity  string
	directory *os.Root
	ancestors []os.FileInfo
}

func admitProtection(root *os.Root, name, identity string) (*toolProtection, error) {
	if mkdirRequestForProtection(name).validate() != nil {
		return nil, fmt.Errorf("invalid protected path")
	}
	p := &toolProtection{name: name, identity: identity}
	for current := "."; ; {
		info, err := root.Lstat(current)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("protected ancestry unavailable")
		}
		p.ancestors = append(p.ancestors, info)
		if current == name {
			break
		}
		if current == "." {
			current = strings.Split(name, "/")[0]
		} else {
			current += "/" + strings.Split(strings.TrimPrefix(name, current+"/"), "/")[0]
		}
	}
	if fileIdentity(p.ancestors[len(p.ancestors)-1]) != identity {
		return nil, fmt.Errorf("protected identity mismatch")
	}
	directory, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	p.directory = directory
	if err := p.confirm(root); err != nil {
		directory.Close()
		return nil, err
	}
	return p, nil
}

func mkdirRequestForProtection(name string) request {
	parents := false
	return request{Operation: "mkdir", Path: name, TimeoutMs: 5000, Parents: &parents}
}

func (p *toolProtection) confirm(root *os.Root) error {
	info, err := p.directory.Stat(".")
	if err != nil || fileIdentity(info) != p.identity {
		return fmt.Errorf("protected descriptor changed")
	}
	parts := strings.Split(p.name, "/")
	for i, admitted := range p.ancestors {
		name := "."
		if i > 0 {
			name = strings.Join(parts[:i], "/")
		}
		current, err := root.Lstat(name)
		if err != nil || !current.IsDir() || !os.SameFile(admitted, current) {
			return fmt.Errorf("protected ancestry changed")
		}
	}
	return nil
}

func (p *toolProtection) check(info os.FileInfo, target bool) error {
	inside, err := protectedContains(p.directory, info)
	if err != nil {
		return err
	}
	if inside {
		return errProtectedTool
	}
	if target {
		for _, ancestor := range p.ancestors {
			if os.SameFile(info, ancestor) {
				return errProtectedTool
			}
		}
	}
	return nil
}

// Resolve descendant aliases by identity, including aliases directly to a
// nested directory or file which never pass through the protected pathname.
func protectedContains(root *os.Root, wanted os.FileInfo) (bool, error) {
	info, err := root.Stat(".")
	if err != nil {
		return false, err
	}
	if os.SameFile(info, wanted) {
		return true, nil
	}
	stream, err := root.Open(".")
	if err != nil {
		return false, err
	}
	defer stream.Close()
	for {
		entries, readErr := stream.ReadDir(128)
		for _, entry := range entries {
			info, err := root.Lstat(entry.Name())
			if err != nil {
				return false, err
			}
			if os.SameFile(info, wanted) {
				return true, nil
			}
			if info.IsDir() {
				child, err := root.OpenRoot(entry.Name())
				if err != nil {
					return false, err
				}
				opened, statErr := child.Stat(".")
				if statErr != nil || !os.SameFile(info, opened) {
					child.Close()
					return false, fmt.Errorf("protected child changed")
				}
				found, err := protectedContains(child, wanted)
				child.Close()
				if err != nil || found {
					return found, err
				}
			}
		}
		if readErr == io.EOF {
			return false, nil
		}
		if readErr != nil {
			return false, readErr
		}
	}
}

func (p *toolProtection) checkEntry(root *os.Root, name string, target bool) error {
	info, err := root.Stat(name)
	if err != nil {
		// An outside or dangling symlink may be unlinked without following it.
		link, linkErr := root.Lstat(name)
		if linkErr == nil && link.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		return err
	}
	return p.check(info, target)
}

func (p *toolProtection) admit(root *os.Root, r request) error {
	if r.Operation != "mkdir" && r.Operation != "remove" && r.Operation != "push" && r.Operation != "push-stream" && r.Operation != "push-cleanup" {
		return fmt.Errorf("unsupported protected operation")
	}
	if err := p.confirm(root); err != nil {
		return err
	}
	parts := strings.Split(r.Path, "/")
	for i := range parts {
		err := p.checkEntry(root, strings.Join(parts[:i+1], "/"), i == len(parts)-1)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return err
		}
	}
	if r.Operation == "remove" && *r.Recursive {
		return p.walk(root, r.Path, r.Path, false, root)
	}
	return nil
}

// Both preflight and execution traverse bounded pages through admitted child
// descriptors. Symlinks are inspected for protected aliases but never followed
// for recursive deletion. No opaque RemoveAll can bypass the inode fence.
func (p *toolProtection) checkWalkEntry(parent *os.Root, name, relative string, whole *os.Root) error {
	local, err := parent.Lstat(name)
	if err != nil {
		return err
	}
	global, err := whole.Lstat(relative)
	if err != nil || !os.SameFile(local, global) {
		return fmt.Errorf("removal ancestry changed")
	}
	return p.checkEntry(whole, relative, true)
}

func (p *toolProtection) walk(parent *os.Root, name, relative string, remove bool, whole *os.Root) error {
	info, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := p.checkWalkEntry(parent, name, relative, whole); err != nil {
		return err
	}
	if info.IsDir() {
		child, err := parent.OpenRoot(name)
		if err != nil {
			return err
		}
		defer child.Close()
		opened, err := child.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			return fmt.Errorf("removal directory changed")
		}
		if err := p.check(opened, true); err != nil {
			return err
		}
		stream, err := child.Open(".")
		if err != nil {
			return err
		}
		defer stream.Close()
		for {
			entries, readErr := stream.ReadDir(128)
			for _, entry := range entries {
				if err := p.walk(child, entry.Name(), path.Join(relative, entry.Name()), remove, whole); err != nil {
					return err
				}
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	if remove {
		current, err := parent.Lstat(name)
		if err != nil || !os.SameFile(info, current) {
			return fmt.Errorf("removal entry changed")
		}
		if err := p.checkWalkEntry(parent, name, relative, whole); err != nil {
			return err
		}
		return parent.Remove(name)
	}
	return nil
}

func (p *toolProtection) mkdir(root *os.Root, r request) error {
	parent := root
	var owned []*os.Root
	defer func() {
		for _, directory := range owned {
			directory.Close()
		}
	}()
	parts := strings.Split(r.Path, "/")
	for i, leaf := range parts {
		last := i == len(parts)-1
		prefix := strings.Join(parts[:i+1], "/")
		if err := p.checkEntry(root, prefix, last); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		currentParent, err := root.Stat(path.Dir(prefix))
		admittedParent, statErr := parent.Stat(".")
		if err != nil || statErr != nil || !os.SameFile(currentParent, admittedParent) {
			return fmt.Errorf("creation parent changed")
		}
		if last || *r.Parents {
			err := parent.Mkdir(leaf, 0700)
			if err != nil && (!*r.Parents || !errors.Is(err, os.ErrExist)) {
				return err
			}
		}
		// Resolve an internal sibling alias against the complete App root;
		// opening it against a narrower parent would change existing semantics.
		child, err := root.OpenRoot(prefix)
		if err != nil {
			return err
		}
		owned = append(owned, child)
		info, err := child.Stat(".")
		if err != nil {
			return err
		}
		if err := p.check(info, last); err != nil {
			return err
		}
		parent = child
	}
	return nil
}

func mutateProtected(root *os.Root, r request, p *toolProtection) (mutationResult, error) {
	if r.validate() != nil || p.admit(root, r) != nil {
		return mutationResult{}, fmt.Errorf("protected mutation admission changed")
	}
	var err error
	if r.Operation == "mkdir" {
		err = p.mkdir(root, r)
	} else if *r.Recursive {
		err = p.walk(root, r.Path, r.Path, true, root)
	} else {
		// Pin the parent for the final unlink rather than resolving it again.
		parent, openErr := root.OpenRoot(path.Dir(r.Path))
		if openErr != nil {
			return mutationResult{}, openErr
		}
		defer parent.Close()
		err = p.checkEntry(parent, path.Base(r.Path), true)
		if err == nil {
			err = parent.Remove(path.Base(r.Path))
		}
	}
	if err == nil {
		err = p.confirm(root)
	}
	if err != nil {
		return mutationResult{}, err
	}
	return mutationResult{Protocol: 1, Operation: r.Operation, Path: r.Path, Atomic: false, Completed: true, Parents: r.Parents, Recursive: r.Recursive}, nil
}
