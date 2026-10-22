package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"fmt"
	"strings"
	"testing"
)

func BenchmarkInputsOwnerHistory(b *testing.B) {
	for _, history := range []int{1000, 5000, 10000} {
		b.Run(fmt.Sprint(history), func(b *testing.B) {
			s, err := store.Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			docs := make([]store.Doc, 0, history+10)
			for index := 0; index < history+10; index++ {
				owner := "unrelated"
				if index < 10 {
					owner = "current"
				}
				id := fmt.Sprintf("input-%08d", index)
				input := contracts.NativeInput{InputID: id, OwnerID: owner, DeviceID: "device", Epoch: "1", Payload: map[string]any{"text": strings.Repeat("x", 768)}}
				docs = append(docs, store.Doc{Kind: "input", ID: id, Workspace: "w", Value: input})
			}
			if err = s.Batch(context.Background(), docs, "seed", "benchmark", nil); err != nil {
				b.Fatal(err)
			}
			a := &Authority{Store: s}
			b.ReportAllocs()
			b.ResetTimer()
			for index := 0; index < b.N; index++ {
				rows, err := a.Inputs(context.Background(), "current")
				if err != nil || len(rows) != 10 {
					b.Fatal(len(rows), err)
				}
			}
		})
	}
}
