package netplane

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// This baseline includes real TCP proxying, encrypted immutable BLOBs,
// SQLite FULL/fullfsync group commits, and final flow publication. It deliberately
// measures the product capture path rather than an in-memory transport stub.
func BenchmarkHTTPProxyCaptureAndPersist(b *testing.B) {
	for _, size := range []int{4 << 10, 64 << 10} {
		for _, concurrency := range []int{1, 8, 32} {
			b.Run(fmt.Sprintf("bytes=%d/concurrency=%d", size, concurrency), func(b *testing.B) {
				db, err := store.Open(b.TempDir())
				if err != nil {
					b.Fatal(err)
				}
				b.Cleanup(func() { db.Close() })
				ctx := context.Background()
				if err := db.Put(ctx, "workspace", "bench", "bench", contracts.Workspace{WorkspaceID: "bench", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
					b.Fatal(err)
				}
				priv := privacy.New(privacy.NewMemoryKeys())
				events, err := evidence.New(db, priv)
				if err != nil {
					b.Fatal(err)
				}
				n := New(db, events, priv)
				b.Cleanup(func() { n.Close() })
				body := bytes.Repeat([]byte{'x'}, size)
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Write(body)
				}))
				b.Cleanup(origin.Close)
				session, err := n.Open(ctx, Session{WorkspaceID: "bench", DeviceID: "bench-device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
				if err != nil {
					b.Fatal(err)
				}
				proxyURL, _ := url.Parse("http://" + session.Address)
				transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), MaxConnsPerHost: concurrency, MaxIdleConns: concurrency, MaxIdleConnsPerHost: concurrency, DisableCompression: true}
				b.Cleanup(transport.CloseIdleConnections)
				client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
				preload := 0
				if declared, exists := os.LookupEnv("VILOX_BENCH_PRELOAD_EVIDENCE"); exists {
					var err error
					preload, err = strconv.Atoi(declared)
					if err != nil || preload < 0 || preload > 10000 {
						b.Fatal("invalid bounded benchmark history size")
					}
				}
				for i := 0; i < preload; i++ {
					if _, err := events.Put(ctx, "bench", "benchmark_history", body, true, "unmasked"); err != nil {
						b.Fatal(err)
					}
				}
				var next atomic.Int64
				failures := make(chan error, concurrency)
				b.SetBytes(int64(size))
				b.ReportAllocs()
				b.ResetTimer()
				var workers sync.WaitGroup
				for worker := 0; worker < concurrency; worker++ {
					workers.Add(1)
					go func() {
						defer workers.Done()
						for next.Add(1) <= int64(b.N) {
							response, err := client.Get(origin.URL + "/capture")
							if err != nil {
								failures <- err
								return
							}
							count, readErr := io.Copy(io.Discard, response.Body)
							response.Body.Close()
							if readErr != nil || count != int64(size) || response.StatusCode != 200 {
								failures <- fmt.Errorf("actual HTTP response: status=%d bytes=%d error=%v", response.StatusCode, count, readErr)
								return
							}
						}
					}()
				}
				workers.Wait()
				close(failures)
				for err := range failures {
					b.Fatal(err)
				}
				// Receiving response bytes does not prove deferred evidence writes
				// finished. Include their final durable closed publication in timing.
				deadline := time.NewTimer(10 * time.Second)
				defer deadline.Stop()
				for {
					wake := db.Wake()
					var completed int
					if err := db.DB.QueryRowContext(ctx, `SELECT count(*) FROM docs WHERE kind='flow' AND workspace='bench' AND json_extract(body,'$.lifecycle')='closed' AND coalesce(json_extract(body,'$.incomplete'),0)=0`).Scan(&completed); err != nil {
						b.Fatal(err)
					}
					if completed == b.N {
						break
					}
					select {
					case <-wake:
					case <-deadline.C:
						b.Fatalf("capture persistence incomplete: %d/%d", completed, b.N)
					}
				}
				b.StopTimer()
				var objects, decoded, exchanges, bodies, streams int
				if err := db.DB.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(json_extract(body,'$.kind')='decoded_response_body'),0),coalesce(sum(json_extract(body,'$.kind')='network_exchange'),0),coalesce(sum(json_extract(body,'$.kind')='response_body'),0),coalesce(sum(json_extract(body,'$.kind')='network_stream_body'),0) FROM docs WHERE kind='evidence' AND workspace='bench' AND json_extract(body,'$.availability')='available'`).Scan(&objects, &decoded, &exchanges, &bodies, &streams); err != nil {
					b.Fatal(err)
				}
				var chunks, flowChunks int
				if err := db.DB.QueryRowContext(ctx, `SELECT count(*) FROM docs WHERE kind='network_stream_chunk' AND workspace='bench'`).Scan(&chunks); err != nil {
					b.Fatal(err)
				}
				if err := db.DB.QueryRowContext(ctx, `SELECT coalesce(sum(json_extract(body,'$.streamChunkCount')),0) FROM docs WHERE kind='flow' AND workspace='bench'`).Scan(&flowChunks); err != nil {
					b.Fatal(err)
				}
				// Pass-through capture has three metadata checkpoints, the final
				// upstream body, and live stream batches whose count depends on I/O.
				if objects != preload+b.N*4+streams || decoded != 0 || exchanges != b.N*3 || bodies != b.N || streams < b.N || streams != chunks || chunks != flowChunks {
					b.Fatalf("capture evidence incomplete: objects=%d decoded=%d exchanges=%d bodies=%d streamBodies=%d chunks=%d flowChunks=%d requests=%d", objects, decoded, exchanges, bodies, streams, chunks, flowChunks, b.N)
				}
				b.ReportMetric(float64(objects-preload)/float64(b.N), "objects/req")
				b.ReportMetric(float64(chunks)/float64(b.N), "stream_chunks/req")
				b.ReportMetric(float64(preload), "history_objects")
				b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
			})
		}
	}
}
