package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchYouTubePlaylistAndContinue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		if cont, _ := req["continuation"].(string); cont == "PL_CONT_2" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"onResponseReceivedActions": []any{
					map[string]any{
						"appendContinuationItemsAction": map[string]any{
							"continuationItems": []any{
								map[string]any{
									"playlistVideoRenderer": map[string]any{
										"videoId":         "plvid000002",
										"title":           map[string]any{"runs": []any{map[string]any{"text": "Track Two"}}},
										"shortBylineText": map[string]any{"runs": []any{map[string]any{"text": "Artist B"}}},
										"lengthText":      map[string]any{"simpleText": "04:10"},
									},
								},
							},
						},
					},
				},
			})
			return
		}
		if req["browseId"] != "VLPL123456" {
			t.Fatalf("browseId = %v, want VLPL123456", req["browseId"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"header": map[string]any{
				"playlistHeaderRenderer": map[string]any{
					"title":         map[string]any{"simpleText": "Rock en Español"},
					"ownerText":     map[string]any{"runs": []any{map[string]any{"text": "Curador"}}},
					"numVideosText": map[string]any{"runs": []any{map[string]any{"text": "2 videos"}}},
				},
			},
			"contents": map[string]any{
				"twoColumnBrowseResultsRenderer": map[string]any{
					"tabs": []any{
						map[string]any{
							"tabRenderer": map[string]any{
								"content": map[string]any{
									"sectionListRenderer": map[string]any{
										"contents": []any{
											map[string]any{
												"itemSectionRenderer": map[string]any{
													"contents": []any{
														map[string]any{
															"playlistVideoListRenderer": map[string]any{
																"contents": []any{
																	map[string]any{
																		"playlistVideoRenderer": map[string]any{
																			"videoId":         "plvid000001",
																			"title":           map[string]any{"runs": []any{map[string]any{"text": "Track One"}}},
																			"shortBylineText": map[string]any{"runs": []any{map[string]any{"text": "Soda Stereo"}}},
																			"lengthText":      map[string]any{"simpleText": "05:18"},
																		},
																	},
																	map[string]any{
																		"continuationItemRenderer": map[string]any{
																			"continuationEndpoint": map[string]any{
																				"continuationCommand": map[string]any{"token": "PL_CONT_2"},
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
									},
								},
							},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	p1, err := FetchYouTubePlaylist(context.Background(), srv.Client(), srv.URL, "PL123456", "es")
	if err != nil {
		t.Fatalf("FetchYouTubePlaylist err: %v", err)
	}
	if p1.Title != "Rock en Español" || len(p1.Videos) != 1 || p1.Videos[0].ID != "plvid000001" || p1.Continuation != "PL_CONT_2" {
		t.Fatalf("unexpected playlist page1: %+v", p1)
	}

	p2, err := FetchYouTubePlaylistContinue(context.Background(), srv.Client(), srv.URL, p1.Continuation, "es")
	if err != nil {
		t.Fatalf("FetchYouTubePlaylistContinue err: %v", err)
	}
	if len(p2.Videos) != 1 || p2.Videos[0].ID != "plvid000002" {
		t.Fatalf("unexpected playlist page2: %+v", p2)
	}
}
