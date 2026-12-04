package views

import (
	"testing"

	"github.com/e12jassir/iutui/internal/app"
	"github.com/e12jassir/iutui/internal/catalog"
	"github.com/e12jassir/iutui/internal/tui/theme"
	"github.com/e12jassir/iutui/internal/tui/thumbs"
)

func BenchmarkRenderHome120x36(b *testing.B) {
	s := newTestState(app.ViewHome, 120, 36)
	defer s.Close()
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Render(s, th, tr)
	}
}

func BenchmarkRenderHome156x45(b *testing.B) {
	s := newTestState(app.ViewHome, 156, 45)
	defer s.Close()
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Render(s, th, tr)
	}
}

func BenchmarkRenderDetailsPanel156x45(b *testing.B) {
	s := newTestState(app.ViewHome, 156, 45)
	defer s.Close()
	s.ShowDetails = true
	s.DetailsVideo = fixedVideos()[0]
	s.Details = catalog.VideoDetails{
		VideoID:     "vid001",
		Title:       "Soda Stereo - De Música Ligera",
		Channel:     "Soda Stereo Oficial",
		Subscribers: "2M",
		Views:       "142M vistas",
		Likes:       "1.2M",
		Description: "00:00 Intro\n01:15 Riff principal\n03:40 Outro en vivo.",
		Timestamps: []catalog.VideoTimestamp{
			{Seconds: 0, Label: "00:00", Title: "Intro"},
			{Seconds: 75, Label: "01:15", Title: "Riff principal"},
		},
		Related: fixedVideos()[1:4],
	}
	th := theme.DefaultTheme()
	tr := thumbs.NewTextRenderer()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Render(s, th, tr)
	}
}
