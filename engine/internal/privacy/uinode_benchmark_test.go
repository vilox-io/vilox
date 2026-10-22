package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"fmt"
	"testing"
)

func BenchmarkRedactUIHierarchy(b *testing.B) {
	for _, depth := range []int{16, 128, 512} {
		b.Run(fmt.Sprintf("depth_%d", depth), func(b *testing.B) {
			context, err := New(NewMemoryKeys()).ForWorkspace(harmonyPublicWorkspace())
			if err != nil {
				b.Fatal(err)
			}
			node := contracts.UINode{NodeID: "leaf", Text: "public leaf", Bounds: []int64{0, 0, 100, 100}, Enabled: true}
			for index := 1; index < depth; index++ {
				node = contracts.UINode{NodeID: fmt.Sprint(index), Text: "public parent", Bounds: []int64{0, 0, 100, 100}, Enabled: true, Children: []contracts.UINode{node}}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				context.RedactValue(node)
			}
		})
	}
}
