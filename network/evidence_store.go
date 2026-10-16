package network

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

// EvidenceStore keeps bodies on disk and indexes exact native evidence windows.
// Reservations are made under the configuration lock; all serialization, disk
// I/O and admission backpressure occur after that lock has been released.
type EvidenceStore struct {
	db            *bolt.DB
	mu            sync.Mutex
	changed       *sync.Cond
	next, settled uint64
	done          map[uint64]bool
	errors        map[string]string
	admission     chan struct{}
	flowLocks     [64]sync.Mutex
}

type storedFlow struct {
	Flow     Flow   `json:"flow"`
	Active   bool   `json:"active"`
	Revision uint64 `json:"revision"`
}

var flowBucket = []byte("flows")
var bodyBucket = []byte("bodies")
var windowBucket = []byte("windows")
var historyBucket = []byte("peers")

// History browsing reads committed metadata, without waiting for unrelated
// long-lived requests or loading their bodies. Pages are explicitly live.
func (e *EvidenceStore) historyPage(after string, limit int) (map[string]any, error) {
	if limit < 1 || limit > 200 || len(after) > 256 {
		return nil, fmt.Errorf("invalid history page")
	}
	flows := []Flow{}
	next := ""
	err := e.db.View(func(tx *bolt.Tx) error {
		cursor := tx.Bucket(flowBucket).Cursor()
		key, value := cursor.First()
		if after != "" {
			key, value = cursor.Seek([]byte(after))
			if string(key) == after {
				key, value = cursor.Next()
			}
		}
		for ; key != nil; key, value = cursor.Next() {
			if len(flows) == limit {
				next = flows[len(flows)-1].ID
				break
			}
			var row storedFlow
			if err := json.Unmarshal(value, &row); err != nil {
				return err
			}
			if row.Flow.ID != string(key) {
				return fmt.Errorf("history identity differs")
			}
			flows = append(flows, flowMetadata(row.Flow))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	pending := e.next - e.settled - uint64(len(e.done))
	e.mu.Unlock()
	return map[string]any{"protocol": 1, "scope": "committed-history-index-page", "live": true, "bodiesIncluded": false, "flows": flows, "nextCursor": next, "pendingWrites": pending}, nil
}

func (s *Service) HistoryPage(after string, limit int) (map[string]any, error) {
	s.mu.Lock()
	evidence := s.evidence
	s.mu.Unlock()
	if evidence == nil {
		return nil, fmt.Errorf("durable history is unavailable")
	}
	return evidence.historyPage(after, limit)
}

func OpenEvidenceStore(file string) (*EvidenceStore, uint64, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return nil, 0, err
	}
	db, err := bolt.Open(file, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, 0, err
	}
	e := &EvidenceStore{db: db, done: map[uint64]bool{}, errors: map[string]string{}, admission: make(chan struct{}, 128)}
	e.changed = sync.NewCond(&e.mu)
	var epoch uint64
	err = db.Update(func(tx *bolt.Tx) error {
		// Read manifests are private, short-lived snapshots. No reader from a
		// previous process can own one after the database has reopened.
		if tx.Bucket([]byte("reads")) != nil {
			if err := tx.DeleteBucket([]byte("reads")); err != nil {
				return err
			}
		}
		for _, name := range [][]byte{flowBucket, bodyBucket, windowBucket, historyBucket, []byte("control"), []byte("interceptions"), []byte("reads")} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		var err error
		epoch, err = tx.Bucket(windowBucket).NextSequence()
		if last, _ := tx.Bucket(windowBucket).Cursor().Last(); len(last) >= 20 {
			generation, parseErr := strconv.ParseUint(string(last[:20]), 10, 64)
			if parseErr != nil {
				return parseErr
			}
			if generation >= epoch {
				epoch = generation + 1
				err = tx.Bucket(windowBucket).SetSequence(epoch)
			}
		}
		return err
	})
	if err != nil {
		db.Close()
		return nil, 0, err
	}
	return e, epoch, nil
}

func evidenceWindow(generation, scope uint64, peer string) string {
	return fmt.Sprintf("%020d/%s/%020d", generation, peer, scope)
}

func (e *EvidenceStore) reserve(f Flow, archive string) func() {
	e.mu.Lock()
	e.next++
	sequence := e.next
	e.mu.Unlock()
	return func() {
		e.admission <- struct{}{}
		defer func() { <-e.admission }()
		lock := &e.flowLocks[int(f.ID[0])%len(e.flowLocks)]
		lock.Lock()
		defer lock.Unlock()
		// Slice contents are immutable native receipts. Copy only the appendable
		// frame vector at reservation time; body bytes are never JSON-cloned.
		body, err := json.Marshal(storedFlow{f, f.active, sequence})
		meta := f
		meta.RequestBytes = nil
		meta.ResponseBytes = nil
		meta.UpstreamBytes = nil
		meta.RequestJSON = nil
		meta.ResponseJSON = nil
		meta.UpstreamJSON = nil
		meta.RequestMetadata = nil
		meta.ResponseMetadata = nil
		meta.WebSocketFrames = nil
		meta.AppliedPatches = nil
		meta.RequestHeaders = nil
		meta.ResponseHeaders = nil
		meta.Trailers = nil
		metadata, metaErr := json.Marshal(storedFlow{meta, f.active, sequence})
		if err == nil {
			err = metaErr
		}
		wrote := false
		if err == nil {
			err = e.db.Update(func(tx *bolt.Tx) error {
				key := []byte(f.ID)
				previous := tx.Bucket(flowBucket).Get(key)
				if previous != nil {
					var old storedFlow
					if err := json.Unmarshal(previous, &old); err != nil {
						return err
					}
					if old.Revision > sequence {
						return nil
					}
				}
				wrote = true
				if err := tx.Bucket(flowBucket).Put(key, metadata); err != nil {
					return err
				}
				if err := tx.Bucket(bodyBucket).Put(evidenceBodyKey(f.ID, sequence), body); err != nil {
					return err
				}
				index, err := tx.Bucket(windowBucket).CreateBucketIfNotExists([]byte(evidenceWindow(f.CaptureGeneration, f.ScopeGeneration, f.ClientAddress)))
				if err != nil {
					return err
				}
				if err = index.Put(key, nil); err != nil {
					return err
				}
				peer, err := tx.Bucket(historyBucket).CreateBucketIfNotExists([]byte(f.ClientAddress))
				if err != nil {
					return err
				}
				return peer.Put(key, nil)
			})
		}
		if err == nil && wrote && archive != "" {
			name := filepath.Join(archive, "flow_"+f.ID+".json")
			var raw []byte
			raw, err = json.Marshal(f)
			if err == nil {
				err = atomicEvidenceFile(name, raw)
			}
		}
		e.mu.Lock()
		if err != nil {
			e.errors[evidenceWindow(f.CaptureGeneration, f.ScopeGeneration, f.ClientAddress)] = "flow evidence could not be committed"
		}
		e.done[sequence] = true
		for e.done[e.settled+1] {
			delete(e.done, e.settled+1)
			e.settled++
		}
		e.changed.Broadcast()
		e.mu.Unlock()
	}
}

func atomicEvidenceFile(name string, raw []byte) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".evidence-")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(raw)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary, name)
	}
	return err
}

func (e *EvidenceStore) watermark() uint64 { e.mu.Lock(); defer e.mu.Unlock(); return e.next }
func (e *EvidenceStore) barrier(watermark uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for e.settled < watermark {
		e.changed.Wait()
	}
}
func (e *EvidenceStore) failure(generation, scope uint64, peer string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.errors[evidenceWindow(generation, scope, peer)]
}

// Read only the selected window index. History is an explicit, separate query.
func (e *EvidenceStore) read(generation uint64, scopes map[string]uint64, peer string, history, full bool) ([]Flow, error) {
	result := []Flow{}
	err := e.db.View(func(tx *bolt.Tx) error {
		bodies := tx.Bucket(flowBucket)
		if full {
			bodies = tx.Bucket(bodyBucket)
		}
		readIndex := func(index *bolt.Bucket) error {
			if index == nil {
				return nil
			}
			return index.ForEach(func(id, _ []byte) error {
				raw := tx.Bucket(flowBucket).Get(id)
				if raw == nil {
					return fmt.Errorf("indexed flow is missing")
				}
				var record storedFlow
				if err := json.Unmarshal(raw, &record); err != nil {
					return err
				}
				if full {
					if err := json.Unmarshal(bodies.Get(evidenceBodyKey(string(id), record.Revision)), &record); err != nil {
						return err
					}
				}
				record.Flow.active = record.Active
				result = append(result, record.Flow)
				return nil
			})
		}
		if history {
			if peer != "" {
				return readIndex(tx.Bucket(historyBucket).Bucket([]byte(peer)))
			}
			return tx.Bucket(historyBucket).ForEach(func(key, value []byte) error {
				if value == nil {
					return readIndex(tx.Bucket(historyBucket).Bucket(key))
				}
				return nil
			})
		}
		if peer != "" {
			return readIndex(tx.Bucket(windowBucket).Bucket([]byte(evidenceWindow(generation, scopes[peer], peer))))
		}
		prefix := fmt.Sprintf("%020d/", generation)
		cursor := tx.Bucket(windowBucket).Cursor()
		for key, value := cursor.Seek([]byte(prefix)); key != nil && len(key) >= len(prefix) && string(key[:len(prefix)]) == prefix; key, value = cursor.Next() {
			if value != nil {
				continue
			}
			suffix := string(key[len(prefix):])
			split := len(suffix) - 21
			if split < 0 {
				continue
			}
			client := suffix[:split]
			scope, err := strconv.ParseUint(suffix[split+1:], 10, 64)
			if err != nil {
				return err
			}
			if scope == scopes[client] {
				if err := readIndex(tx.Bucket(windowBucket).Bucket(key)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return result, err
}

func (e *EvidenceStore) close() error { e.barrier(e.watermark()); return e.db.Close() }

func (e *EvidenceStore) unknownCount(generation uint64, scopes map[string]uint64, known map[string]bool) (int, error) {
	count := 0
	prefix := fmt.Sprintf("%020d/", generation)
	err := e.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket(windowBucket)
		cursor := root.Cursor()
		for key, value := cursor.Seek([]byte(prefix)); key != nil && len(key) >= len(prefix) && string(key[:len(prefix)]) == prefix; key, value = cursor.Next() {
			if value != nil {
				continue
			}
			suffix := string(key[len(prefix):])
			split := len(suffix) - 21
			if split < 0 {
				continue
			}
			peer := suffix[:split]
			scope, err := strconv.ParseUint(suffix[split+1:], 10, 64)
			if err != nil {
				return err
			}
			if !known[peer] && scope == scopes[peer] {
				count += root.Bucket(key).Stats().KeyN
			}
		}
		return nil
	})
	return count, err
}

type EvidenceRead struct {
	store           *EvidenceStore
	id              string
	total, inflight int
	unassigned      int
}
type evidenceReadItem struct {
	Body     string          `json:"body"`
	Metadata json.RawMessage `json:"metadata"`
}

func evidenceBodyKey(id string, revision uint64) []byte {
	return []byte(fmt.Sprintf("%s/%020d", id, revision))
}

// A manifest pins immutable flow revisions on disk, without keeping a Bolt
// transaction open across HTTP requests. Long readers cannot hold the mmap
// remap lock or block flow commits and session restoration.
func (e *EvidenceStore) beginRead(generation, scope uint64, client string, scopes map[string]uint64, known map[string]bool) (*EvidenceRead, error) {
	view := &EvidenceRead{store: e, id: randomID()}
	err := e.db.Update(func(tx *bolt.Tx) error {
		manifest, err := tx.Bucket([]byte("reads")).CreateBucket([]byte(view.id))
		if err != nil {
			return err
		}
		index := tx.Bucket(windowBucket).Bucket([]byte(evidenceWindow(generation, scope, client)))
		if index != nil {
			err = index.ForEach(func(id, _ []byte) error {
				var record storedFlow
				if err := json.Unmarshal(tx.Bucket(flowBucket).Get(id), &record); err != nil {
					return err
				}
				body := evidenceBodyKey(string(id), record.Revision)
				if tx.Bucket(bodyBucket).Get(body) == nil {
					return fmt.Errorf("indexed flow body is missing")
				}
				item, err := json.Marshal(evidenceReadItem{string(body), json.RawMessage(tx.Bucket(flowBucket).Get(id))})
				if err != nil {
					return err
				}
				if err := manifest.Put([]byte(fmt.Sprintf("%020d", view.total)), item); err != nil {
					return err
				}
				view.total++
				if record.Active {
					view.inflight++
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		prefix := fmt.Sprintf("%020d/", generation)
		cursor := tx.Bucket(windowBucket).Cursor()
		for key, value := cursor.Seek([]byte(prefix)); key != nil && len(key) >= len(prefix) && string(key[:len(prefix)]) == prefix; key, value = cursor.Next() {
			if value != nil {
				continue
			}
			suffix := string(key[len(prefix):])
			split := len(suffix) - 21
			if split < 0 {
				return fmt.Errorf("invalid evidence window index")
			}
			peer := suffix[:split]
			if !known[peer] && string(key) == evidenceWindow(generation, scopes[peer], peer) {
				view.unassigned += tx.Bucket(windowBucket).Bucket(key).Stats().KeyN
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return view, nil
}
func (r *EvidenceRead) page(offset, limit int, full bool) ([]Flow, error) {
	result := []Flow{}
	err := r.store.db.View(func(tx *bolt.Tx) error {
		manifest := tx.Bucket([]byte("reads")).Bucket([]byte(r.id))
		if manifest == nil {
			return fmt.Errorf("evidence read manifest expired")
		}
		cursor := manifest.Cursor()
		for key, raw := cursor.Seek([]byte(fmt.Sprintf("%020d", offset))); key != nil && len(result) < limit; key, raw = cursor.Next() {
			var item evidenceReadItem
			if err := json.Unmarshal(raw, &item); err != nil {
				return err
			}
			var record storedFlow
			data := []byte(item.Metadata)
			if full {
				data = tx.Bucket(bodyBucket).Get([]byte(item.Body))
			}
			if err := json.Unmarshal(data, &record); err != nil {
				return err
			}
			record.Flow.active = record.Active
			if !full {
				record.Flow = flowMetadata(record.Flow)
			}
			result = append(result, record.Flow)
		}
		return nil
	})
	if err == nil && len(result) != min(limit, r.total-offset) {
		return nil, fmt.Errorf("evidence read manifest is incomplete")
	}
	return result, err
}
func (r *EvidenceRead) close() error {
	return r.store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("reads")).DeleteBucket([]byte(r.id)) })
}

func flowMetadata(f Flow) Flow {
	f.RequestBytes = nil
	f.ResponseBytes = nil
	f.UpstreamBytes = nil
	f.RequestJSON = nil
	f.ResponseJSON = nil
	f.UpstreamJSON = nil
	f.RequestMetadata = nil
	f.ResponseMetadata = nil
	f.WebSocketFrames = nil
	f.AppliedPatches = nil
	f.RequestHeaders = nil
	f.ResponseHeaders = nil
	f.Trailers = nil
	return f
}

func (e *EvidenceStore) reserveFailure(f InterceptionFailure, archive string) func() {
	e.mu.Lock()
	e.next++
	sequence := e.next
	e.mu.Unlock()
	return func() {
		e.admission <- struct{}{}
		defer func() { <-e.admission }()
		lock := &e.flowLocks[int(f.ID[0])%len(e.flowLocks)]
		lock.Lock()
		defer lock.Unlock()
		raw, err := json.Marshal(struct {
			Failure  InterceptionFailure `json:"failure"`
			Revision uint64              `json:"revision"`
		}{f, sequence})
		wrote := false
		if err == nil {
			err = e.db.Update(func(tx *bolt.Tx) error {
				bucket := tx.Bucket([]byte("interceptions"))
				if previous := bucket.Get([]byte(f.ID)); previous != nil {
					var old struct {
						Revision uint64 `json:"revision"`
					}
					if err := json.Unmarshal(previous, &old); err != nil {
						return err
					}
					if old.Revision > sequence {
						return nil
					}
				}
				wrote = true
				return bucket.Put([]byte(f.ID), raw)
			})
		}
		if err == nil && wrote && archive != "" {
			var data []byte
			data, err = json.Marshal(f)
			if err == nil {
				err = atomicEvidenceFile(filepath.Join(archive, "intercept_"+f.ID+".json"), data)
			}
		}
		e.mu.Lock()
		if err != nil {
			e.errors[evidenceWindow(f.CaptureGeneration, f.ScopeGeneration, f.ClientAddress)] = "interception evidence could not be committed"
		}
		e.done[sequence] = true
		for e.done[e.settled+1] {
			delete(e.done, e.settled+1)
			e.settled++
		}
		e.changed.Broadcast()
		e.mu.Unlock()
	}
}
func (e *EvidenceStore) readFailures(peer string) ([]InterceptionFailure, error) {
	result := []InterceptionFailure{}
	err := e.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("interceptions")).ForEach(func(_, raw []byte) error {
			var record struct {
				Failure InterceptionFailure `json:"failure"`
			}
			if err := json.Unmarshal(raw, &record); err != nil {
				return err
			}
			if peer == "" || record.Failure.ClientAddress == peer {
				result = append(result, record.Failure)
			}
			return nil
		})
	})
	return result, err
}
func (e *EvidenceStore) windowFailure(generation uint64, scopes map[string]uint64, known map[string]bool, client string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, failure := range e.errors {
		prefix := fmt.Sprintf("%020d/", generation)
		if len(key) < len(prefix)+21 || key[:len(prefix)] != prefix {
			continue
		}
		suffix := key[len(prefix):]
		peer := suffix[:len(suffix)-21]
		if key == evidenceWindow(generation, scopes[peer], peer) && (client == "" || peer == client || !known[peer]) {
			return failure
		}
	}
	return ""
}
