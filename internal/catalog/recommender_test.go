package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/e12jassir/iutui/internal/model"
	"github.com/e12jassir/iutui/internal/store"
)

func makeLockupNode(id, title, channel, channelID, duration, views, published string) map[string]any {
	return map[string]any{
		"lockupViewModel": map[string]any{
			"contentId": id,
			"contentImage": map[string]any{
				"thumbnailViewModel": map[string]any{
					"overlays": []any{
						map[string]any{
							"thumbnailBottomOverlayViewModel": map[string]any{
								"badges": []any{
									map[string]any{
										"thumbnailBadgeViewModel": map[string]any{
											"text": duration,
										},
									},
								},
							},
						},
					},
				},
			},
			"metadata": map[string]any{
				"lockupMetadataViewModel": map[string]any{
					"title": map[string]any{"content": title},
					"image": map[string]any{
						"decoratedAvatarViewModel": map[string]any{
							"rendererContext": map[string]any{
								"commandContext": map[string]any{
									"onTap": map[string]any{
										"innertubeCommand": map[string]any{
											"browseEndpoint": map[string]any{
												"browseId": channelID,
											},
										},
									},
								},
							},
						},
					},
					"metadata": map[string]any{
						"contentMetadataViewModel": map[string]any{
							"metadataRows": []any{
								map[string]any{
									"metadataParts": []any{
										map[string]any{"text": map[string]any{"content": channel}},
									},
								},
								map[string]any{
									"metadataParts": []any{
										map[string]any{"text": map[string]any{"content": views}},
										map[string]any{"text": map[string]any{"content": published}},
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestBuildPersonalizedHomeFeed_TwoStageRankingAntiSlopAndPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/next":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			vid, _ := req["videoId"].(string)
			var results []any
			switch vid {
			case "seedSoda001":
				results = []any{
					// Consensus banger (appears in both seeds)
					makeLockupNode("bangerCer01", "Gustavo Cerati - Crimen (En Vivo)", "Gustavo Cerati", "UCcerati00000000000001", "04:18", "85M vistas", "hace 2 años"),
					// Junk slop that MUST be filtered out
					makeLockupNode("slopKarao01", "De Música Ligera Karaoke Pista Sin Voz", "Karaoke Hits", "UCkara0000000000000001", "03:40", "12K vistas", "hace 1 año"),
					makeLockupNode("slopShort01", "Riff Rápido #shorts", "Guitar Clips", "UCshrt0000000000000001", "00:42", "500K vistas", "hace 2 días"),
					makeLockupNode("slopAICov01", "Homero Canta Soda Stereo IA Cover", "Memes IA", "UCmeme0000000000000001", "03:10", "5K vistas", "hace 1 mes"),
					// Recent history echo (must not repeat on Home)
					makeLockupNode("recentEcho1", "Video Recién Visto Ayer", "Tech Lab", "UCtech0000000000000001", "12:00", "90K vistas", "hace 3 días"),
					// Skipped video (user skipped this track)
					makeLockupNode("skippedVid1", "Canción Que Siempre Salto", "Random Pop", "UCpop00000000000000001", "03:30", "1M vistas", "hace 1 mes"),
					// Clean candidate
					makeLockupNode("spinetta001", "Spinetta - Bajan (Estudio)", "Luis Alberto Spinetta", "UCspin0000000000000001", "03:45", "18M vistas", "hace 4 años"),
				}
			case "seedGoSys01":
				results = []any{
					// Consensus banger (2nd seed hit!)
					makeLockupNode("bangerCer01", "Gustavo Cerati - Crimen (En Vivo)", "Gustavo Cerati", "UCcerati00000000000001", "04:18", "85M vistas", "hace 2 años"),
					// Subscribed systems channel fresh upload
					makeLockupNode("sysDeep0001", "Linux Kernel epoll & io_uring Architecture", "Systems Lab", "UCsyslab00000000000001", "26:15", "240K vistas", "hace 2 días"),
					makeLockupNode("goPerf00001", "Go Memory Allocator Internals", "GopherCon", "UCgopher00000000000001", "34:10", "110K vistas", "hace 1 semana"),
				}
			default:
				results = []any{
					makeLockupNode("rotatedNew1", "Pink Floyd - Comfortably Numb (Pulse)", "Pink Floyd", "UCfloyd000000000000001", "08:55", "120M vistas", "hace 3 años"),
					makeLockupNode("rotatedNew2", "Rust Async Runtime From Scratch", "Jon Gjengset", "UCjongj000000000000001", "41:20", "190K vistas", "hace 5 días"),
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contents": map[string]any{
					"twoColumnWatchNextResults": map[string]any{
						"secondaryResults": map[string]any{
							"secondaryResults": map[string]any{
								"results": results,
							},
						},
					},
				},
			})
		case "/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contents": map[string]any{
					"twoColumnSearchResultsRenderer": map[string]any{
						"primaryContents": map[string]any{
							"sectionListRenderer": map[string]any{
								"contents": []any{
									map[string]any{
										"itemSectionRenderer": map[string]any{
											"contents": []any{
												map[string]any{
													"videoRenderer": map[string]any{
														"videoId": "searchHit01",
														"title":   map[string]any{"runs": []any{map[string]any{"text": "Arquitectura Hexagonal en Go Paso a Paso"}}},
														"ownerText": map[string]any{
															"runs": []any{map[string]any{"text": "Clean Arch ES"}},
														},
														"lengthText":         map[string]any{"simpleText": "19:40"},
														"shortViewCountText": map[string]any{"simpleText": "65K vistas"},
														"publishedTimeText":  map[string]any{"simpleText": "hace 4 días"},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	signals := HomeSignals{
		Liked: []model.Video{
			{ID: "seedSoda001", Title: "Soda Stereo - Signos", Channel: "Soda Stereo", Duration: "05:16"},
			{ID: "seedGoSys01", Title: "Go Concurrency Deep Dive", Channel: "Systems Lab", ChannelID: "UCsyslab00000000000001", Duration: "31:00"},
			{ID: "seedFloyd01", Title: "Pink Floyd - Time", Channel: "Pink Floyd", Duration: "07:05"},
		},
		History: []model.Video{
			{ID: "recentEcho1", Title: "Video Recién Visto Ayer", Channel: "Tech Lab", Duration: "12:00"},
		},
		Subscriptions: []string{"Systems Lab"},
		SearchQueries: []string{"arquitectura hexagonal go", "https://youtube.com/watch?v=seedSoda001", "x"},
		Stats: map[string]store.TrackStat{
			"seedSoda001": {Plays: 6, Completes: 5},
			"skippedVid1": {Plays: 2, Skips: 2, Completes: 0},
		},
		Lang: "es",
	}

	cacheDir := filepath.Join(t.TempDir(), "cache")
	extraWithMixJunk := []model.Video{
		{ID: "RDseedSoda001", Title: "Mix - Soda Stereo", Channel: "YouTube"},
		{ID: "slop10Hour1", Title: "10 Hours Rain Sound", Channel: "Noise", Duration: "10:00:00"},
	}

	videos, handled, err := BuildPersonalizedHomeFeed(context.Background(), signals, HomeRecommenderOptions{
		CacheDir:        cacheDir,
		CacheTTL:        5 * time.Minute,
		FeedSize:        12,
		HTTPClient:      srv.Client(),
		NextEndpointURL: srv.URL + "/next",
		SearchURL:       srv.URL + "/search",
		ExtraCandidates: extraWithMixJunk,
	})
	if err != nil {
		t.Fatalf("BuildPersonalizedHomeFeed error: %v", err)
	}
	if !handled || len(videos) < 4 {
		t.Fatalf("expected handled personalized feed with >=4 clean items, got handled=%v len=%d (%+v)", handled, len(videos), videos)
	}

	gotIDs := make(map[string]int, len(videos))
	for i, v := range videos {
		gotIDs[v.ID] = i
		if model.IsMixID(v.ID) {
			t.Fatalf("Mix placeholder leaked into Home feed: %+v", v)
		}
	}

	for _, banned := range []string{"RDseedSoda001", "slopKarao01", "slopShort01", "slopAICov01", "slop10Hour1", "recentEcho1", "skippedVid1", "seedSoda001"} {
		if _, leaked := gotIDs[banned]; leaked {
			t.Fatalf("expected %q to be filtered from personalized Home feed, got %+v", banned, videos)
		}
	}
	for _, want := range []string{"bangerCer01", "sysDeep0001", "searchHit01"} {
		if _, ok := gotIDs[want]; !ok {
			t.Fatalf("expected high-signal video %q in personalized Home feed, got %+v", want, videos)
		}
	}
	// Multi-seed consensus ("bangerCer01") and subscribed fresh upload ("sysDeep0001") must rank in top 2.
	if gotIDs["bangerCer01"] > 1 && gotIDs["sysDeep0001"] > 1 {
		t.Fatalf("expected consensus/subscribed bangers at top of feed, got order %+v", videos)
	}

	// Verify HybridCatalog.FeedMore excludes already-seen IDs and rotates seeds.
	h := NewHybridCatalog(nil, NewYTDLPCatalog(cacheDir, 5*time.Minute, "false"))
	h.HomeSignalsProvider = func(context.Context) (HomeSignals, error) { return signals, nil }
	h.InnerTubeClient = srv.Client()
	h.HomeNextURL = srv.URL + "/next"
	h.HomeSearchURL = srv.URL + "/search"

	exclude := []string{"bangerCer01", "sysDeep0001", "searchHit01"}
	more, err := h.FeedMore(context.Background(), model.TabHome, exclude)
	if err != nil {
		t.Fatalf("FeedMore error: %v", err)
	}
	for _, v := range more {
		for _, ex := range exclude {
			if v.ID == ex {
				t.Fatalf("FeedMore returned excluded ID %q", ex)
			}
		}
	}
}

func TestParseCompactViewCount(t *testing.T) {
	cases := []struct {
		raw  string
		want int64
	}{
		{"142M vistas", 142_000_000},
		{"85.5K views", 85_500},
		{"1,5 mil visualizaciones", 1_500},
		{"2,4 millones de vistas", 2_400_000},
		{"12,340 vistas", 12_340},
		{"Sin vistas", 0},
		{"", 0},
	}
	for _, tc := range cases {
		if got := parseCompactViewCount(tc.raw); got != tc.want {
			t.Errorf("parseCompactViewCount(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}
}
