package catalog

import (
	"math"
	"testing"
)

func FuzzParseTimestamps(f *testing.F) {
	f.Add("00:00 Intro\n01:23:45 Finale")
	f.Add("Chapter at 12:34 - Section A\nNo timestamp line")
	f.Add("99:99:99:::")
	f.Add("")

	f.Fuzz(func(t *testing.T, desc string) {
		got := ParseTimestamps(desc)
		for _, ts := range got {
			if math.IsNaN(ts.Seconds) || ts.Seconds < 0 {
				t.Fatalf("invalid negative/NaN timestamp %+v from %q", ts, desc)
			}
			if ts.Label == "" {
				t.Fatalf("empty Label in %+v from %q", ts, desc)
			}
		}
	})
}

func FuzzEncodeSearchParams(f *testing.F) {
	f.Add("views", "today", "short", "video")
	f.Add("", "", "", "")
	f.Add("invalid", "bad", "none", "weird")

	f.Fuzz(func(t *testing.T, sort, date, dur, kind string) {
		_ = EncodeSearchParams(SearchFilter{
			Sort:       sort,
			UploadDate: date,
			Duration:   dur,
			Type:       kind,
		})
	})
}
