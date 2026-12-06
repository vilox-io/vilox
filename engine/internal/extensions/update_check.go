package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// CheckResult is the update-check outcome of one upstream-tracked plugin:
// current when the pinned commit is still the newest touching its path,
// update when upstream moved ahead, gone when the path no longer exists on
// the tracked ref, unknown when the check itself could not complete.
type CheckResult struct {
	PluginID string `json:"pluginId"`
	Status   string `json:"status"`
	Commit   string `json:"commit,omitempty"`
	Date     string `json:"date,omitempty"`
	Message  string `json:"message,omitempty"`
	Error    string `json:"error,omitempty"`
}

// checkCacheDuration throttles how often one plugin asks GitLab; the cached
// result serves repeat checks inside the window.
const checkCacheDuration = 12 * time.Hour

type cachedCheck struct {
	CheckedAt string      `json:"checkedAt"`
	Result    CheckResult `json:"result"`
}

func (m Manager) checkCachePath(id string) string {
	return filepath.Join(m.directory(), "check-cache", id+".json")
}

func (m Manager) readCheckCache(id string) (CheckResult, bool) {
	b, err := os.ReadFile(m.checkCachePath(id))
	if err != nil {
		return CheckResult{}, false
	}
	var cached cachedCheck
	if json.Unmarshal(b, &cached) != nil {
		return CheckResult{}, false
	}
	at, err := time.Parse(time.RFC3339, cached.CheckedAt)
	if err != nil || time.Since(at) >= checkCacheDuration {
		return CheckResult{}, false
	}
	return cached.Result, true
}

func (m Manager) writeCheckCache(id string, result CheckResult) error {
	if err := os.MkdirAll(filepath.Dir(m.checkCachePath(id)), 0700); err != nil {
		return err
	}
	b, err := json.Marshal(cachedCheck{CheckedAt: time.Now().UTC().Format(time.RFC3339), Result: result})
	if err != nil {
		return err
	}
	return os.WriteFile(m.checkCachePath(id), b, 0600)
}

// forgetCheckCache drops the cached verdict when a plugin is updated,
// reinstalled or removed: the next check asks upstream again.
func (m Manager) forgetCheckCache(id string) {
	_ = os.Remove(m.checkCachePath(id))
}

// CheckUpdates reports the update status of upstream-tracked plugins. pluginID
// empty checks all of them, one GitLab request per plugin, concurrent across
// plugins. Results are cached at the state root; a fresh cache answers without
// a network call. Plugins without upstream metadata are not checked.
func (m Manager) CheckUpdates(ctx context.Context, pluginID string, store *Store) ([]CheckResult, error) {
	plugins, err := m.List()
	if err != nil {
		return nil, err
	}
	tracked := []Installed{}
	for _, plugin := range plugins {
		if plugin.Upstream == nil {
			continue
		}
		if pluginID != "" && plugin.ID != pluginID {
			continue
		}
		tracked = append(tracked, plugin)
	}
	if pluginID != "" && len(tracked) == 0 {
		return nil, errors.New("PLUGIN_UPSTREAM_NOT_TRACKED")
	}
	if len(tracked) == 0 {
		return []CheckResult{}, nil
	}
	results := make([]CheckResult, len(tracked))
	var wait sync.WaitGroup
	for i, plugin := range tracked {
		wait.Add(1)
		go func() {
			defer wait.Done()
			results[i] = m.checkOne(ctx, plugin, store)
		}()
	}
	wait.Wait()
	sort.Slice(results, func(i, j int) bool { return results[i].PluginID < results[j].PluginID })
	return results, nil
}

func (m Manager) checkOne(ctx context.Context, plugin Installed, store *Store) CheckResult {
	if cached, ok := m.readCheckCache(plugin.ID); ok {
		return cached
	}
	result := CheckResult{PluginID: plugin.ID}
	upstream := plugin.Upstream
	sha, date, message, err := store.LastCommit(ctx, upstream.Path, upstream.Ref)
	switch {
	case err == nil:
		result.Commit, result.Date, result.Message = sha, date, message
		if upstream.Commit == sha {
			result.Status = "current"
		} else {
			result.Status = "update"
		}
	case IsGone(err):
		result.Status = "gone"
	default:
		result.Status = "unknown"
		result.Error = strings.TrimSpace(err.Error())
	}
	_ = m.writeCheckCache(plugin.ID, result)
	return result
}
