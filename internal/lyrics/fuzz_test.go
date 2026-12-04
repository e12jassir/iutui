package lyrics

import (
	"math"
	"testing"
)

func FuzzParseLRC(f *testing.F) {
	f.Add("[00:12.34]Hola mundo\n[01:02.00][02:00.50]Estribillo\n[bad]ignored")
	f.Add("")
	f.Add("[999:59.999]Edge case")

	f.Fuzz(func(t *testing.T, raw string) {
		lines := ParseLRC(raw)
		for i, l := range lines {
			if math.IsNaN(l.Time) || math.IsInf(l.Time, 0) || l.Time < 0 {
				t.Fatalf("invalid Time %v at %d", l.Time, i)
			}
			if i > 0 && lines[i-1].Time > l.Time {
				t.Fatalf("unsorted timestamps: %v > %v", lines[i-1].Time, l.Time)
			}
		}
	})
}
