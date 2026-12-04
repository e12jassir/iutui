package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchChannelTabAndContinue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		if cont, _ := req["continuation"].(string); cont == "CH_CONT_2" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"onResponseReceivedActions": []any{
					map[string]any{
						"appendContinuationItemsAction": map[string]any{
							"continuationItems": []any{
								map[string]any{
									"richItemRenderer": map[string]any{
										"content": map[string]any{
											"lockupViewModel": map[string]any{
												"contentId": "chvid000003",
												"metadata": map[string]any{
													"lockupMetadataViewModel": map[string]any{
														"title": map[string]any{"content": "Third Video"},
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
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]any{
				"channelMetadataRenderer": map[string]any{
					"title":       "Rick Astley",
					"description": "Official channel bio",
					"externalId":  "UCuAXFkgsw1L7xaCfnd5JJOw",
				},
			},
			"header": map[string]any{
				"pageHeaderRenderer": map[string]any{
					"content": map[string]any{
						"pageHeaderViewModel": map[string]any{
							"metadata": map[string]any{
								"contentMetadataViewModel": map[string]any{
									"metadataRows": []any{
										map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "@RickAstleyYT"}}}},
										map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "4,56 M de suscriptores"}}}},
									},
								},
							},
						},
					},
				},
			},
			"contents": map[string]any{
				"twoColumnBrowseResultsRenderer": map[string]any{
					"tabs": []any{
						map[string]any{
							"tabRenderer": map[string]any{
								"selected": true,
								"content": map[string]any{
									"richGridRenderer": map[string]any{
										"contents": []any{
											map[string]any{
												"richItemRenderer": map[string]any{
													"content": map[string]any{
														"lockupViewModel": map[string]any{
															"contentId": "chvid000001",
															"metadata": map[string]any{
																"lockupMetadataViewModel": map[string]any{
																	"title": map[string]any{"content": "Small Video"},
																	"metadata": map[string]any{
																		"contentMetadataViewModel": map[string]any{
																			"metadataRows": []any{
																				map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "Rick Astley"}}}},
																				map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "50 K vistas"}}}},
																			},
																		},
																	},
																},
															},
														},
													},
												},
											},
											map[string]any{
												"richItemRenderer": map[string]any{
													"content": map[string]any{
														"lockupViewModel": map[string]any{
															"contentId": "chvid000002",
															"metadata": map[string]any{
																"lockupMetadataViewModel": map[string]any{
																	"title": map[string]any{"content": "Mega Hit"},
																	"metadata": map[string]any{
																		"contentMetadataViewModel": map[string]any{
																			"metadataRows": []any{
																				map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "Rick Astley"}}}},
																				map[string]any{"metadataParts": []any{map[string]any{"text": map[string]any{"content": "1.8 M vistas"}}}},
																			},
																		},
																	},
																},
															},
														},
													},
												},
											},
											map[string]any{
												"continuationItemRenderer": map[string]any{
													"continuationEndpoint": map[string]any{
														"continuationCommand": map[string]any{"token": "CH_CONT_2"},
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

	page, err := FetchChannelTab(context.Background(), srv.Client(), srv.URL, "UCuAXFkgsw1L7xaCfnd5JJOw", ChannelTabPopular, "es")
	if err != nil {
		t.Fatalf("FetchChannelTab err: %v", err)
	}
	if page.Title != "Rick Astley" || page.Subscribers != "4,56 M de suscriptores" || page.Handle != "@RickAstleyYT" || page.Description != "Official channel bio" {
		t.Fatalf("unexpected channel meta: %+v", page)
	}
	// Popular tab fallback sorts by views descending when no sort chip continuation exists.
	if len(page.Videos) != 2 || page.Videos[0].ID != "chvid000002" {
		t.Fatalf("expected popular sort to place 1.8 M video first, got %+v", page.Videos)
	}
	if page.Continuation != "CH_CONT_2" {
		t.Fatalf("Continuation = %q, want CH_CONT_2", page.Continuation)
	}

	page2, err := FetchChannelContinue(context.Background(), srv.Client(), srv.URL, page.Continuation, "es")
	if err != nil {
		t.Fatalf("FetchChannelContinue err: %v", err)
	}
	if len(page2.Videos) != 1 || page2.Videos[0].ID != "chvid000003" {
		t.Fatalf("unexpected page2 videos: %+v", page2.Videos)
	}
}
