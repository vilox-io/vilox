package network

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	bolt "go.etcd.io/bbolt"
)

// ImportEvidenceHistory migrates an explicitly exported legacy history into a
// new database. It streams one receipt at a time and never replaces a database.
// Interrupted requests and the original completeness metadata stay historical;
// importing cannot establish a business pass or recover already lost traffic.
func ImportEvidenceHistory(source, destination string) (map[string]int, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("history source must be a regular file")
	}
	if _, err = os.Lstat(destination); !os.IsNotExist(err) {
		return nil, fmt.Errorf("evidence destination must not already exist")
	}
	if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".evidence-import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	temporary := filepath.Join(dir, "evidence.db")
	store, _, err := OpenEvidenceStore(temporary)
	if err != nil {
		return nil, err
	}
	defer store.db.Close()
	input, err := os.Open(source)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	decoder := json.NewDecoder(input)
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, fmt.Errorf("history must be an object")
	}
	counts := map[string]int{"flows": 0, "interceptionFailures": 0}
	seen := map[string]bool{}
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return nil, fmt.Errorf("invalid or duplicate history field")
		}
		seen[key] = true
		if key != "flows" && key != "interceptionFailures" {
			var value json.RawMessage
			if err = decoder.Decode(&value); err != nil {
				return nil, err
			}
			if err = store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("control")).Put([]byte("legacy-history/"+key), value) }); err != nil {
				return nil, err
			}
			continue
		}
		token, err = decoder.Token()
		if err != nil || token != json.Delim('[') {
			return nil, fmt.Errorf("history records must be arrays")
		}
		// Only this unpublished offline database is held by the transaction. Limit
		// buffered work, not retained history, and avoid one fsync per receipt.
		for decoder.More() {
			admitted := 0
			err = store.db.Update(func(tx *bolt.Tx) error {
				bytes := 0
				for admitted < 64 && bytes < 8<<20 && decoder.More() {
					sequence := uint64(counts["flows"] + counts["interceptionFailures"] + admitted + 1)
					written, writeErr := importHistoryRecord(tx, decoder, key, sequence)
					if writeErr != nil {
						return writeErr
					}
					bytes += written
					admitted++
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			counts[key] += admitted
		}
		if _, err = decoder.Token(); err != nil {
			return nil, err
		}
	}
	if _, err = decoder.Token(); err != nil {
		return nil, err
	}
	if !seen["flows"] {
		return nil, fmt.Errorf("history flows are missing")
	}
	var extra any
	if err = decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("history has trailing content")
	}
	if err = store.db.Sync(); err != nil {
		return nil, err
	}
	if err = store.db.Close(); err != nil {
		return nil, err
	}
	// An exclusive hard link publishes only the complete, closed database.
	if err = os.Link(temporary, destination); err != nil {
		return nil, err
	}
	directory, err := os.Open(filepath.Dir(destination))
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	if err = directory.Sync(); err != nil {
		return nil, err
	}
	return counts, nil
}

// Write the same immutable body revision and indexes as live evidence. The
// caller's private import transaction owns duplicate detection atomically.
func importHistoryRecord(tx *bolt.Tx, decoder *json.Decoder, kind string, sequence uint64) (int, error) {
	if kind == "interceptionFailures" {
		var failure InterceptionFailure
		if err := decoder.Decode(&failure); err != nil {
			return 0, err
		}
		if failure.ID == "" {
			return 0, fmt.Errorf("history interception identity missing")
		}
		bucket := tx.Bucket([]byte("interceptions"))
		if bucket.Get([]byte(failure.ID)) != nil {
			return 0, fmt.Errorf("duplicate history interception identity")
		}
		raw, err := json.Marshal(struct {
			Failure  InterceptionFailure `json:"failure"`
			Revision uint64              `json:"revision"`
		}{failure, sequence})
		if err != nil {
			return 0, err
		}
		return len(raw), bucket.Put([]byte(failure.ID), raw)
	}
	var flow Flow
	if err := decoder.Decode(&flow); err != nil {
		return 0, err
	}
	if flow.ID == "" || flow.StartedAt == "" {
		return 0, fmt.Errorf("history flow identity or timestamp missing")
	}
	key := []byte(flow.ID)
	if tx.Bucket(flowBucket).Get(key) != nil {
		return 0, fmt.Errorf("duplicate history flow identity")
	}
	flow.active = flow.EndedAt == ""
	body, err := json.Marshal(storedFlow{flow, flow.active, sequence})
	if err != nil {
		return 0, err
	}
	metadata, err := json.Marshal(storedFlow{flowMetadata(flow), flow.active, sequence})
	if err != nil {
		return 0, err
	}
	if err = tx.Bucket(flowBucket).Put(key, metadata); err != nil {
		return 0, err
	}
	if err = tx.Bucket(bodyBucket).Put(evidenceBodyKey(flow.ID, sequence), body); err != nil {
		return 0, err
	}
	index, err := tx.Bucket(windowBucket).CreateBucketIfNotExists([]byte(evidenceWindow(flow.CaptureGeneration, flow.ScopeGeneration, flow.ClientAddress)))
	if err != nil {
		return 0, err
	}
	if err = index.Put(key, nil); err != nil {
		return 0, err
	}
	peer, err := tx.Bucket(historyBucket).CreateBucketIfNotExists([]byte(flow.ClientAddress))
	if err != nil {
		return 0, err
	}
	return len(body) + len(metadata), peer.Put(key, nil)
}
