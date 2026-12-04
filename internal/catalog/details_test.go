package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseTimestamps(t *testing.T) {
	desc := `Capítulo del video:
00:00 Introducción al tema
02:15 - Configuración inicial
[1:05:30] Parte avanzada
Out-of-order 00:30 Resumen rápido
02:15 Duplicado que se ignora
No es timestamp 99:99 aquí`

	got := ParseTimestamps(desc)
	if len(got) != 4 {
		t.Fatalf("ParseTimestamps len = %d, want 4 (%+v)", len(got), got)
	}
	want := []struct {
		sec   float64
		label string
		title string
	}{
		{0, "00:00", "Introducción al tema"},
		{30, "00:30", "Out-of-order Resumen rápido"},
		{135, "02:15", "Configuración inicial"},
		{3930, "1:05:30", "Parte avanzada"},
	}
	for i, w := range want {
		if got[i].Seconds != w.sec || got[i].Label != w.label || got[i].Title != w.title {
			t.Errorf("ts[%d] = %+v, want (%v, %q, %q)", i, got[i], w.sec, w.label, w.title)
		}
	}
}

func TestDetailsClientFetchDetailsAndComments(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}

		if cont, _ := req["continuation"].(string); cont != "" {
			if cont == "TOK_INIT" || cont == "TOK_NEWEST" {
				resp := map[string]any{
					"onResponseReceivedEndpoints": []any{
						map[string]any{
							"reloadContinuationItemsCommand": map[string]any{
								"continuationItems": []any{
									map[string]any{
										"commentsHeaderRenderer": map[string]any{
											"countText": map[string]any{
												"runs": []any{
													map[string]any{"text": "1.234"},
													map[string]any{"text": " comentarios"},
												},
											},
											"sortMenu": map[string]any{
												"sortFilterSubMenuRenderer": map[string]any{
													"subMenuItems": []any{
														map[string]any{
															"serviceEndpoint": map[string]any{
																"continuationCommand": map[string]any{"token": "TOK_TOP"},
															},
														},
														map[string]any{
															"serviceEndpoint": map[string]any{
																"continuationCommand": map[string]any{"token": "TOK_NEWEST"},
															},
														},
													},
												},
											},
										},
									},
									map[string]any{
										"commentThreadRenderer": map[string]any{
											"renderingPriority": "RENDERING_PRIORITY_PINNED_COMMENT",
											"commentViewModel": map[string]any{
												"commentViewModel": map[string]any{
													"commentKey": "KEY_1",
												},
											},
										},
									},
									map[string]any{
										"continuationItemRenderer": map[string]any{
											"continuationEndpoint": map[string]any{
												"continuationCommand": map[string]any{"token": "TOK_PAGE_2"},
											},
										},
									},
								},
							},
						},
					},
					"frameworkUpdates": map[string]any{
						"entityBatchUpdate": map[string]any{
							"mutations": []any{
								map[string]any{
									"payload": map[string]any{
										"commentEntityPayload": map[string]any{
											"key": "KEY_1",
											"properties": map[string]any{
												"commentId":     "c1",
												"publishedTime": "hace 2 días",
												"content":       map[string]any{"content": "Tremendo tutorial compadre"},
											},
											"author": map[string]any{
												"displayName": "@esteban",
												"channelId":   "UC1234567890123456789012",
												"isCreator":   true,
											},
											"toolbar": map[string]any{
												"likeCountNotliked":  "420",
												"replyCount":         "12",
												"heartActiveTooltip": "Corazón del creador",
											},
										},
									},
								},
							},
						},
					},
				}
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			resp := map[string]any{
				"onResponseReceivedEndpoints": []any{
					map[string]any{
						"appendContinuationItemsAction": map[string]any{
							"continuationItems": []any{
								map[string]any{
									"commentThreadRenderer": map[string]any{
										"commentViewModel": map[string]any{
											"commentViewModel": map[string]any{"commentKey": "KEY_2"},
										},
									},
								},
							},
						},
					},
				},
				"frameworkUpdates": map[string]any{
					"entityBatchUpdate": map[string]any{
						"mutations": []any{
							map[string]any{
								"payload": map[string]any{
									"commentEntityPayload": map[string]any{
										"key": "KEY_2",
										"properties": map[string]any{
											"commentId":     "c2",
											"publishedTime": "hace 5 horas",
											"content":       map[string]any{"content": "Segundo comentario"},
										},
										"author":  map[string]any{"displayName": "@gaby"},
										"toolbar": map[string]any{"likeCountNotliked": "7"},
									},
								},
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		watchResp := map[string]any{
			"contents": map[string]any{
				"twoColumnWatchNextResults": map[string]any{
					"results": map[string]any{
						"results": map[string]any{
							"contents": []any{
								map[string]any{
									"videoPrimaryInfoRenderer": map[string]any{
										"title":     map[string]any{"runs": []any{map[string]any{"text": "Go Concurrency Deep Dive"}}},
										"viewCount": map[string]any{"videoViewCountRenderer": map[string]any{"viewCount": map[string]any{"simpleText": "125.000 visualizaciones"}}},
										"dateText":  map[string]any{"simpleText": "12 nov 2025"},
										"videoActions": map[string]any{"menuRenderer": map[string]any{"topLevelButtons": []any{
											map[string]any{"segmentedLikeDislikeButtonViewModel": map[string]any{"likeButtonViewModel": map[string]any{"likeButtonViewModel": map[string]any{"toggleButtonViewModel": map[string]any{"toggleButtonViewModel": map[string]any{"defaultButtonViewModel": map[string]any{"buttonViewModel": map[string]any{"iconName": "LIKE", "title": "8,4 K"}}}}}}}},
										}}},
									},
								},
								map[string]any{
									"videoSecondaryInfoRenderer": map[string]any{
										"attributedDescription": map[string]any{"content": "00:00 Inicio\n05:20 Canales y select"},
										"owner": map[string]any{
											"videoOwnerRenderer": map[string]any{
												"title":               map[string]any{"runs": []any{map[string]any{"text": "Systems Lab"}}},
												"subscriberCountText": map[string]any{"simpleText": "250 K suscriptores"},
												"navigationEndpoint":  map[string]any{"browseEndpoint": map[string]any{"browseId": "UCabc1234567890123456789"}},
											},
										},
									},
								},
								map[string]any{
									"itemSectionRenderer": map[string]any{
										"sectionIdentifier": "comment-item-section",
										"contents": []any{
											map[string]any{
												"continuationItemRenderer": map[string]any{
													"continuationEndpoint": map[string]any{
														"continuationCommand": map[string]any{"token": "TOK_INIT"},
													},
												},
											},
										},
									},
								},
							},
						},
					},
					"secondaryResults": map[string]any{
						"secondaryResults": map[string]any{
							"results": []any{
								map[string]any{
									"lockupViewModel": map[string]any{
										"contentId": "relVid00001",
										"contentImage": map[string]any{
											"thumbnailViewModel": map[string]any{
												"overlays": []any{
													map[string]any{
														"thumbnailBottomOverlayViewModel": map[string]any{
															"badges": []any{
																map[string]any{"thumbnailBadgeViewModel": map[string]any{"text": "14:22"}},
															},
														},
													},
												},
											},
										},
										"metadata": map[string]any{
											"lockupMetadataViewModel": map[string]any{
												"title": map[string]any{"content": "Memory Model in Go"},
												"metadata": map[string]any{
													"contentMetadataViewModel": map[string]any{
														"metadataRows": []any{
															map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "GopherCon"}}}},
															map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "45 K vistas"}}, map[string]any{"text": map[string]any{"content": "hace 1 año"}}}},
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
		}
		_ = json.NewEncoder(w).Encode(watchResp)
	}))
	defer srv.Close()

	client := NewDetailsClient()
	client.EndpointURL = srv.URL
	client.HTTPClient = srv.Client()
	client.TTL = time.Hour

	d, err := client.FetchDetails(context.Background(), "dQw4w9WgXcQ", "es")
	if err != nil {
		t.Fatalf("FetchDetails err: %v", err)
	}
	if d.Title != "Go Concurrency Deep Dive" || d.Likes != "8,4 K" || d.Subscribers != "250 K suscriptores" {
		t.Fatalf("unexpected details header: %+v", d)
	}
	if len(d.Timestamps) != 2 || d.Timestamps[1].Seconds != 320 {
		t.Fatalf("unexpected timestamps: %+v", d.Timestamps)
	}
	if d.CommentsToken != "TOK_INIT" {
		t.Fatalf("CommentsToken = %q, want TOK_INIT", d.CommentsToken)
	}
	if len(d.Related) != 1 || d.Related[0].ID != "relVid00001" || d.Related[0].Duration != "14:22" {
		t.Fatalf("unexpected related videos: %+v", d.Related)
	}

	// Second call must hit cache without hitting HTTP server.
	hitsBefore := hits.Load()
	_, err = client.FetchDetails(context.Background(), "dQw4w9WgXcQ", "es")
	if err != nil {
		t.Fatalf("cached FetchDetails err: %v", err)
	}
	if hits.Load() != hitsBefore {
		t.Fatalf("expected cached FetchDetails not to make HTTP request")
	}

	page1, err := client.FetchComments(context.Background(), d.CommentsToken, "es")
	if err != nil {
		t.Fatalf("FetchComments page1 err: %v", err)
	}
	if page1.TotalCount != "1.234 comentarios" || page1.NextToken != "TOK_PAGE_2" || page1.SortTokens["newest"] != "TOK_NEWEST" {
		t.Fatalf("unexpected comments page1 meta: %+v", page1)
	}
	if len(page1.Comments) != 1 || !page1.Comments[0].IsPinned || !page1.Comments[0].IsHearted || page1.Comments[0].Author != "@esteban" {
		t.Fatalf("unexpected comment 1: %+v", page1.Comments)
	}

	page2, err := client.FetchComments(context.Background(), page1.NextToken, "es")
	if err != nil {
		t.Fatalf("FetchComments page2 err: %v", err)
	}
	if len(page2.Comments) != 1 || page2.Comments[0].ID != "c2" || page2.Comments[0].Author != "@gaby" {
		t.Fatalf("unexpected comment 2: %+v", page2.Comments)
	}
}
