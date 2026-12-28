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
	"sync/atomic"

	"github.com/fsnotify/fsnotify"
	"github.com/vilox-io/vilox/engine/contracts"
)

var mockWatchRegistry = struct {
	sync.Mutex
	byPlane map[*Netplane]map[string]*mockWatcher
}{byPlane: map[*Netplane]map[string]*mockWatcher{}}

var mockHitRegistry = struct {
	sync.RWMutex
	byPlane map[*Netplane]map[string]map[string]*atomic.Int64
}{byPlane: map[*Netplane]map[string]map[string]*atomic.Int64{}}

type mockWatcher struct {
	root    string
	watcher *fsnotify.Watcher
	done    chan struct{}
	changes chan struct{}
	once    sync.Once
	wg      sync.WaitGroup
}

func (n *Netplane) ensureMockWatcher(ctx context.Context, workspace string) error {
	mockWatchRegistry.Lock()
	defer mockWatchRegistry.Unlock()
	if mockWatchRegistry.byPlane[n][workspace] != nil {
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
	if mockWatchRegistry.byPlane[n] == nil {
		mockWatchRegistry.byPlane[n] = map[string]*mockWatcher{}
	}
	mockWatchRegistry.byPlane[n][workspace] = owned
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
			state, err := n.loadMockLibrary(context.Background(), workspace)
			if err == nil {
				n.resetMockHits(workspace, state.Library)
				err = n.ReloadScene(workspace)
			}
			if err != nil {
				slog.Warn("Mock library reload failed", "workspace", workspace, "root", w.root, "error", err)
			}
		}
	}
}

func isMockPath(filePath string) bool {
	name := filepath.Base(filePath)
	return name == mockScenesFileName || strings.HasSuffix(name, mockRuleSuffix)
}

func (n *Netplane) stopMockWatchers() error {
	mockWatchRegistry.Lock()
	watchers := mockWatchRegistry.byPlane[n]
	delete(mockWatchRegistry.byPlane, n)
	mockWatchRegistry.Unlock()
	mockHitRegistry.Lock()
	delete(mockHitRegistry.byPlane, n)
	mockHitRegistry.Unlock()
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

// releaseMockWorkspace stops the file watcher owned by one workspace and drops
// its mock hit counters. Watchers for every other workspace keep running.
func (n *Netplane) releaseMockWorkspace(workspace string) {
	mockWatchRegistry.Lock()
	watcher := mockWatchRegistry.byPlane[n][workspace]
	if watcher != nil {
		delete(mockWatchRegistry.byPlane[n], workspace)
	}
	mockWatchRegistry.Unlock()
	mockHitRegistry.Lock()
	if mockHitRegistry.byPlane[n] != nil {
		delete(mockHitRegistry.byPlane[n], workspace)
	}
	mockHitRegistry.Unlock()
	if watcher != nil {
		watcher.once.Do(func() {
			close(watcher.done)
			_ = watcher.watcher.Close()
			watcher.wg.Wait()
		})
	}
}

func (n *Netplane) resetMockHits(workspace string, library contracts.MockLibrary) {
	hits := map[string]*atomic.Int64{}
	scene, err := activeMockScene(&library)
	if err == nil && !scene.Paused {
		for ruleID, raw := range scene.Selections {
			if raw == nil {
				continue
			}
			if _, ok := raw.(string); ok {
				hits[ruleID] = &atomic.Int64{}
			}
		}
	}
	mockHitRegistry.Lock()
	if mockHitRegistry.byPlane[n] == nil {
		mockHitRegistry.byPlane[n] = map[string]map[string]*atomic.Int64{}
	}
	mockHitRegistry.byPlane[n][workspace] = hits
	mockHitRegistry.Unlock()
}

func addMockHits(n *Netplane, workspace string, library *contracts.MockLibrary) {
	mockHitRegistry.RLock()
	hits := mockHitRegistry.byPlane[n][workspace]
	for index := range library.Rules {
		if counter := hits[library.Rules[index].RuleID]; counter != nil {
			library.Rules[index].Hits = counter.Load()
		} else {
			library.Rules[index].Hits = 0
		}
	}
	mockHitRegistry.RUnlock()
}

func (n *Netplane) recordMockHit(workspace, ruleID string) {
	if ruleID == "" {
		return
	}
	mockHitRegistry.Lock()
	if mockHitRegistry.byPlane[n] == nil {
		mockHitRegistry.byPlane[n] = map[string]map[string]*atomic.Int64{}
	}
	if mockHitRegistry.byPlane[n][workspace] == nil {
		mockHitRegistry.byPlane[n][workspace] = map[string]*atomic.Int64{}
	}
	counter := mockHitRegistry.byPlane[n][workspace][ruleID]
	if counter == nil {
		counter = &atomic.Int64{}
		mockHitRegistry.byPlane[n][workspace][ruleID] = counter
	}
	mockHitRegistry.Unlock()
	counter.Add(1)
}
