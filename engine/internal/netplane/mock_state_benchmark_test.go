package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// Local real proxy + the actual FULL SQLite/evidence path. No external server,
// device, fake persistence, or request-time state cache participates.
func BenchmarkMockStateProxy(b *testing.B) {
	for _, stateful := range []bool{false, true} {
		name := "stateless"
		if stateful {
			name = "stateful"
		}
		b.Run(name, func(b *testing.B) {
			db, err := store.Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			if err = db.Put(context.Background(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
				b.Fatal(err)
			}
			ev, err := evidence.New(db)
			if err != nil {
				b.Fatal(err)
			}
			n := New(db, ev)
			defer n.Close()
			rule := Rule{ID: "mock", Action: "mock", Status: 200, Body: strings.Repeat("x", 1024)}
			if stateful {
				rule = Rule{ID: "mock", Action: "mock", State: &contracts.NetworkMockStateSpec{Sequence: []contracts.NetworkMockStep{{Count: 1000000000, Response: contracts.NetworkMockResponse{Status: 200, Body: rule.Body}}}, Exhaustion: "failClosed"}}
			}
			s, err := n.Open(context.Background(), Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
			if err != nil {
				b.Fatal(err)
			}
			proxy, _ := url.Parse("http://" + s.Address)
			transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
			const concurrency = 8
			durations := make([]time.Duration, b.N)
			jobs := make(chan int)
			var group sync.WaitGroup
			b.ReportAllocs()
			b.ResetTimer()
			started := time.Now()
			for range concurrency {
				group.Add(1)
				go func() {
					defer group.Done()
					for i := range jobs {
						begin := time.Now()
						response, err := client.Get("http://mock.invalid/value")
						if err != nil {
							b.Error(err)
							continue
						}
						_, err = io.Copy(io.Discard, response.Body)
						response.Body.Close()
						if err != nil || response.StatusCode != 200 {
							b.Error(response.StatusCode, err)
						}
						durations[i] = time.Since(begin)
					}
				}()
			}
			for i := range b.N {
				jobs <- i
			}
			close(jobs)
			group.Wait()
			elapsed := time.Since(started)
			b.StopTimer()
			sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
			b.ReportMetric(float64(concurrency), "concurrency")
			b.ReportMetric(float64(elapsed.Microseconds())/1000, "total-ms")
			b.ReportMetric(float64(durations[(len(durations)-1)/2].Microseconds())/1000, "p50-ms")
			b.ReportMetric(float64(durations[(len(durations)-1)*95/100].Microseconds())/1000, "p95-ms")
		})
	}
}
