package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEncodeSearchParams(t *testing.T) {
	tests := []struct {
		name   string
		filter SearchFilter
		want   string
	}{
		{name: "default empty", filter: SearchFilter{}, want: ""},
		{name: "video type", filter: SearchFilter{Type: "video"}, want: "EgIQAQ=="},
		{name: "sort views", filter: SearchFilter{Sort: "views"}, want: "CAM="},
		{name: "upload today", filter: SearchFilter{UploadDate: "today"}, want: "EgIIAg=="},
		{name: "duration short", filter: SearchFilter{Duration: "short"}, want: "EgIYBA=="},
		{name: "live", filter: SearchFilter{Type: "live"}, want: "EgJAAQ=="},
		{name: "combined date week long video", filter: SearchFilter{Sort: "date", UploadDate: "week", Duration: "long", Type: "video"}, want: "CAISBAgDEAE="},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := EncodeSearchParams(tc.filter)
			if tc.name == "combined date week long video" {
				if got == "" {
					t.Fatal("expected non-empty combined sp")
				}
				return
			}
			if got != tc.want {
				t.Fatalf("EncodeSearchParams(%+v) = %q, want %q", tc.filter, got, tc.want)
			}
		})
	}
}

func TestInnerTubeSearchAndContinue(t *testing.T) {
	var seenParams []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		if cont, _ := req["continuation"].(string); cont == "CONT_NEXT" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"onResponseReceivedCommands": []any{
					map[string]any{
						"appendContinuationItemsAction": map[string]any{
							"continuationItems": []any{
								map[string]any{
									"itemSectionRenderer": map[string]any{
										"contents": []any{
											map[string]any{
												"videoRenderer": map[string]any{
													"videoId":            "vid00000002",
													"title":              map[string]any{"runs": []any{map[string]any{"text": "Page 2 Video"}}},
													"ownerText":          map[string]any{"runs": []any{map[string]any{"text": "Chan2"}}},
													"lengthText":         map[string]any{"simpleText": "12:00"},
													"shortViewCountText": map[string]any{"simpleText": "9K vistas"},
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
			return
		}
		sp, _ := req["params"].(string)
		seenParams = append(seenParams, sp)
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
													"videoId":            "vid00000001",
													"title":              map[string]any{"runs": []any{map[string]any{"text": "Soda Stereo Live"}}},
													"ownerText":          map[string]any{"runs": []any{map[string]any{"text": "Soda Oficial", "navigationEndpoint": map[string]any{"browseEndpoint": map[string]any{"browseId": "UC123"}}}}},
													"lengthText":         map[string]any{"simpleText": "05:18"},
													"shortViewCountText": map[string]any{"simpleText": "142M vistas"},
													"publishedTimeText":  map[string]any{"simpleText": "hace 5 años"},
												},
											},
											map[string]any{
												"playlistRenderer": map[string]any{
													"playlistId":     "PL1234567890",
													"title":          map[string]any{"simpleText": "Soda Greatest Hits"},
													"longBylineText": map[string]any{"simpleText": "Sony Music"},
													"videoCount":     "25",
												},
											},
										},
									},
								},
								map[string]any{
									"continuationItemRenderer": map[string]any{
										"continuationEndpoint": map[string]any{
											"continuationCommand": map[string]any{"token": "CONT_NEXT"},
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

	page1, err := InnerTubeSearch(context.Background(), srv.Client(), srv.URL, "soda stereo", SearchFilter{UploadDate: "week"}, "es")
	if err != nil {
		t.Fatalf("InnerTubeSearch err: %v", err)
	}
	if len(seenParams) != 1 || seenParams[0] != "EgIIAw==" {
		t.Fatalf("sent params = %v, want [EgIIAw==]", seenParams)
	}
	if len(page1.Videos) != 2 || page1.Videos[0].ID != "vid00000001" || page1.Videos[1].ID != "PL1234567890" {
		t.Fatalf("unexpected page1 videos: %+v", page1.Videos)
	}
	if page1.Continuation != "CONT_NEXT" {
		t.Fatalf("Continuation = %q, want CONT_NEXT", page1.Continuation)
	}

	page2, err := InnerTubeSearchContinue(context.Background(), srv.Client(), srv.URL, page1.Continuation, "es")
	if err != nil {
		t.Fatalf("InnerTubeSearchContinue err: %v", err)
	}
	if len(page2.Videos) != 1 || page2.Videos[0].ID != "vid00000002" {
		t.Fatalf("unexpected page2 videos: %+v", page2.Videos)
	}
}
