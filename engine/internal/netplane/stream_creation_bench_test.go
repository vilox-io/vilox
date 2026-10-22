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
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Includes actual TCP, encrypted evidence and terminal SQLite FULL commits.
// Explicit Content-Length keeps this distinct from the existing streaming
// benchmark: no live chunks are required for a fixed-length response.
func BenchmarkFixedLengthHTTPProxyCaptureAndPersist(b *testing.B) {
	for _, size := range []int{4 << 10, 64 << 10} {
		for _, concurrency := range []int{1, 8} {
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
				p := privacy.New(privacy.NewMemoryKeys())
				ev, err := evidence.New(db, p)
				if err != nil {
					b.Fatal(err)
				}
				n := New(db, ev, p)
				b.Cleanup(func() { n.Close() })
				body := bytes.Repeat([]byte("x"), size)
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Length", fmt.Sprint(len(body)))
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Write(body)
				}))
				b.Cleanup(origin.Close)
				session, err := n.Open(ctx, Session{WorkspaceID: "bench", DeviceID: "bench-device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
				if err != nil {
					b.Fatal(err)
				}
				proxy, _ := url.Parse("http://" + session.Address)
				transport := &http.Transport{Proxy: http.ProxyURL(proxy), MaxConnsPerHost: concurrency, MaxIdleConns: concurrency, MaxIdleConnsPerHost: concurrency, DisableCompression: true}
				b.Cleanup(transport.CloseIdleConnections)
				client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
				var next atomic.Int64
				failures := make(chan error, concurrency)
				var workers sync.WaitGroup
				b.SetBytes(int64(size))
				b.ReportAllocs()
				b.ResetTimer()
				for worker := 0; worker < concurrency; worker++ {
					workers.Add(1)
					go func() {
						defer workers.Done()
						for next.Add(1) <= int64(b.N) {
							response, err := client.Get(origin.URL)
							if err != nil {
								failures <- err
								return
							}
							count, err := io.Copy(io.Discard, response.Body)
							response.Body.Close()
							if err != nil || count != int64(size) || response.StatusCode != 200 {
								failures <- fmt.Errorf("actual HTTP response: bytes=%d status=%d error=%v", count, response.StatusCode, err)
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
				deadline := time.NewTimer(10 * time.Second)
				defer deadline.Stop()
				for {
					wake := db.Wake()
					var closed int
					if err := db.DB.QueryRowContext(ctx, `SELECT count(*) FROM docs WHERE kind='flow' AND workspace='bench' AND json_extract(body,'$.lifecycle')='closed' AND coalesce(json_extract(body,'$.incomplete'),0)=0`).Scan(&closed); err != nil {
						b.Fatal(err)
					}
					if closed == b.N {
						break
					}
					select {
					case <-wake:
					case <-deadline.C:
						b.Fatalf("final durable captures: %d/%d", closed, b.N)
					}
				}
				b.StopTimer()
				var objects, chunks int
				if err := db.DB.QueryRowContext(ctx, `SELECT count(*) FROM docs WHERE kind='evidence' AND workspace='bench' AND json_extract(body,'$.availability')='available'`).Scan(&objects); err != nil {
					b.Fatal(err)
				}
				if err := db.DB.QueryRowContext(ctx, `SELECT count(*) FROM docs WHERE kind='network_stream_chunk' AND workspace='bench'`).Scan(&chunks); err != nil {
					b.Fatal(err)
				}
				if objects != b.N*4 || chunks != 0 {
					b.Fatalf("capture contract changed: objects=%d chunks=%d requests=%d", objects, chunks, b.N)
				}
				b.ReportMetric(float64(objects)/float64(b.N), "objects/req")
				b.ReportMetric(float64(chunks)/float64(b.N), "stream_chunks/req")
			})
		}
	}
}
