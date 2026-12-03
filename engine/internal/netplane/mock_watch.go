package netplane

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"
)

type mockWatcher struct {
	root    string
	watcher *fsnotify.Watcher
	done    chan struct{}
	changes chan struct{}
	once    sync.Once
	wg      sync.WaitGroup
}

func (n *Netplane) ensureMockWatcher(ctx context.Context, workspace string) error {
	n.mockWatcherMu.Lock()
	defer n.mockWatcherMu.Unlock()
	if n.mockWatchers[workspace] != nil {
		return nil
	}
	root, err := n.mockRoot(ctx, workspace)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	owned := &mockWatcher{root: root, watcher: watcher, done: make(chan struct{}), changes: make(chan struct{}, 1)}
	if err := addMockWatchDirs(watcher, root); err != nil {
		watcher.Close()
		return err
	}
	n.mockWatchers[workspace] = owned
	owned.wg.Add(2)
	go owned.readEvents()
	go owned.applyChanges(n, workspace)
	return nil
}

func addMockWatchDirs(watcher *fsnotify.Watcher, root string) error {
	return filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return watcher.Add(filePath)
		}
		return nil
	})
}

func (w *mockWatcher) readEvents() {
	defer w.wg.Done()
	for {
		select {
		case <-w.done:
			return
		case event, ok := <-w.watcher.Events:
			if !ok {
				return
			}
			if event.Op&fsnotify.Create != 0 {
				if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
					_ = addMockWatchDirs(w.watcher, event.Name)
					select {
					case w.changes <- struct{}{}:
					default:
					}
					continue
				}
			}
			if event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			if !isMockPath(event.Name) {
				continue
			}
			select {
			case w.changes <- struct{}{}:
			default:
			}
		case err, ok := <-w.watcher.Errors:
			if !ok {
				return
			}
			slog.Warn("Mock library watcher error", "root", w.root, "error", err)
		}
	}
}

func (w *mockWatcher) applyChanges(n *Netplane, workspace string) {
	defer w.wg.Done()
	for {
		select {
		case <-w.done:
			return
		case <-w.changes:
			if err := n.applyMockFileChange(context.Background(), workspace); err != nil {
				slog.Warn("Mock library reload failed", "workspace", workspace, "root", w.root, "error", err)
			}
		}
	}
}

func (n *Netplane) applyMockFileChange(ctx context.Context, workspace string) error {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return err
	}
	rules, err := n.compileActiveScene(ctx, state.Library)
	if err != nil {
		return err
	}
	if n.mockApplied[workspace] == mockApplyKey(state.Library, rules) {
		return nil
	}
	_, err = n.publishMockLibrary(ctx, workspace)
	return err
}

func isMockPath(filePath string) bool {
	name := filepath.Base(filePath)
	return name == mockScenesFileName || strings.HasSuffix(name, mockRuleSuffix)
}

func (n *Netplane) stopMockWatchers() error {
	n.mockWatcherMu.Lock()
	watchers := n.mockWatchers
	n.mockWatchers = map[string]*mockWatcher{}
	n.mockWatcherMu.Unlock()
	var result error
	for _, watcher := range watchers {
		watcher.once.Do(func() {
			close(watcher.done)
			result = errors.Join(result, watcher.watcher.Close())
			watcher.wg.Wait()
		})
	}
	return result
}
