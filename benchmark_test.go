package excel_test

import (
	"fmt"
	"io"
	"runtime"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

// BenchmarkWrite samples the living heap as rows pass through the writer.
// Use -benchtime=1x to run all four sizes as a single streaming probe.
func BenchmarkWrite(b *testing.B) {
	for _, format := range []excel.Format{excel.CSV, excel.XLSX} {
		for _, size := range []int{100000, 1000000} {
			b.Run(fmt.Sprintf("%s/%d", format, size), func(b *testing.B) {
				var peak uint64
				source := func(yield func(excel.Row, error) bool) {
					for i := range size {
						if i%10000 == 0 {
							var sample runtime.MemStats
							runtime.ReadMemStats(&sample)
							peak = max(peak, sample.HeapAlloc)
						}
						if !yield(excel.Row{int64(i + 1), "confirmed", "pickup", int64(23400)}, nil) {
							return
						}
					}
				}
				for b.Loop() {
					err := excel.Write(b.Context(), io.Discard, format, []string{"id", "status", "fulfillment", "total"}, source)
					if err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(peak)/(1<<20), "MiB-sampled-heap")
			})
		}
	}
}
