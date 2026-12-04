package model

import "testing"

func FuzzParseYouTubeURL(f *testing.F) {
	f.Add("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1m30s")
	f.Add("youtu.be/dQw4w9WgXcQ?t=45")
	f.Add("https://www.youtube.com/playlist?list=PL12345")
	f.Add("https://youtube.com/@midudev")
	f.Add("plain search terms")
	f.Add("")

	f.Fuzz(func(t *testing.T, raw string) {
		kind, _, startSec := ParseYouTubeURL(raw)
		if startSec < 0 {
			t.Fatalf("negative startSec=%d for %q", startSec, raw)
		}
		switch kind {
		case "", "video", "playlist", "channel":
		default:
			t.Fatalf("unexpected kind %q for %q", kind, raw)
		}
	})
}
