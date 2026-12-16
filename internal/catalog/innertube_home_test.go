package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/e12jassir/iutui/internal/model"
)

func TestAuthenticatedYouTubeHome_SessionIndexAndContinuation(t *testing.T) {
	tmp := t.TempDir()
	jarPath := filepath.Join(tmp, "cookies.txt")
	cookieData := strings.Join([]string{
		"# Netscape HTTP Cookie File",
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\tSAPISID\tsapisid-val",
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-1PAPISID\tp1-val",
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-3PAPISID\tp3-val",
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\tLOGIN_INFO\tlogin-val",
	}, "\n") + "\n"
	if err := os.WriteFile(jarPath, []byte(cookieData), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotAuthUser, gotPageID, gotAuthHeader string
	var browseCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			initData := map[string]any{
				"responseContext": map[string]any{
					"mainAppWebResponseContext": map[string]any{"loggedOut": false},
				},
				"contents": map[string]any{
					"twoColumnBrowseResultsRenderer": map[string]any{
						"tabs": []any{
							map[string]any{
								"tabRenderer": map[string]any{
									"content": map[string]any{
										"richGridRenderer": map[string]any{
											"contents": []any{
												// Ad slot must be skipped.
												map[string]any{
													"adSlotRenderer": map[string]any{
														"videoRenderer": map[string]any{
															"videoId": "adVid123456",
															"title":   map[string]any{"simpleText": "Promoted Ad"},
														},
													},
												},
												// Modern lockupViewModel video.
												map[string]any{
													"richItemRenderer": map[string]any{
														"content": map[string]any{
															"lockupViewModel": map[string]any{
																"contentId":   "rustLinx123",
																"contentType": "LOCKUP_CONTENT_TYPE_VIDEO",
																"metadata": map[string]any{
																	"lockupMetadataViewModel": map[string]any{
																		"title": map[string]any{"content": "8 Herramientas en Rust y Linux"},
																		"image": map[string]any{
																			"decoratedAvatarViewModel": map[string]any{
																				"rendererContext": map[string]any{
																					"commandContext": map[string]any{
																						"onTap": map[string]any{
																							"innertubeCommand": map[string]any{
																								"browseEndpoint": map[string]any{"browseId": "UCtech123"},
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
																							map[string]any{"text": map[string]any{"content": "Antwny"}},
																						},
																					},
																					map[string]any{
																						"metadataParts": []any{
																							map[string]any{"text": map[string]any{"content": "95K vistas"}},
																							map[string]any{"text": map[string]any{"content": "hace 2 días"}},
																						},
																					},
																				},
																			},
																		},
																	},
																},
																"contentImage": map[string]any{
																	"thumbnailViewModel": map[string]any{
																		"image": map[string]any{
																			"sources": []any{map[string]any{"url": "https://i.ytimg.com/vi/rustLinx123/hqdefault.jpg"}},
																		},
																		"overlays": []any{
																			map[string]any{
																				"thumbnailBottomOverlayViewModel": map[string]any{
																					"badges": []any{
																						map[string]any{
																							"thumbnailBadgeViewModel": map[string]any{"text": "14:22"},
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
												// Playlist lockup must be skipped.
												map[string]any{
													"richItemRenderer": map[string]any{
														"content": map[string]any{
															"lockupViewModel": map[string]any{
																"contentId":   "PL123456789",
																"contentType": "LOCKUP_CONTENT_TYPE_PLAYLIST",
															},
														},
													},
												},
												// Classic videoRenderer.
												map[string]any{
													"richItemRenderer": map[string]any{
														"content": map[string]any{
															"videoRenderer": map[string]any{
																"videoId":            "zeldaBotw99",
																"title":              map[string]any{"runs": []any{map[string]any{"text": "Zelda Breath of the Wild"}}},
																"ownerText":          map[string]any{"runs": []any{map[string]any{"text": "MR Games"}}},
																"lengthText":         map[string]any{"simpleText": "18:05"},
																"shortViewCountText": map[string]any{"simpleText": "220K vistas"},
																"publishedTimeText":  map[string]any{"simpleText": "hace 5 días"},
															},
														},
													},
												},
												map[string]any{
													"continuationItemRenderer": map[string]any{
														"continuationEndpoint": map[string]any{
															"continuationCommand": map[string]any{"token": "cont-page-2"},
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
			initBytes, _ := json.Marshal(initData)
			html := `<html><script>ytcfg.set({"LOGGED_IN":true,"INNERTUBE_CLIENT_VERSION":"2.20261214.00.00","SESSION_INDEX":"1","DELEGATED_SESSION_ID":"10999888"});</script><script>var ytInitialData = ` + string(initBytes) + `;</script></html>`
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(html))
		case "/browse":
			callNum := browseCalls.Add(1)
			gotAuthUser = r.Header.Get("X-Goog-AuthUser")
			gotPageID = r.Header.Get("X-Goog-PageId")
			gotAuthHeader = r.Header.Get("Authorization")
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)

			var resp map[string]any
			if callNum == 1 {
				resp = map[string]any{
					"onResponseReceivedActions": []any{
						map[string]any{
							"appendContinuationItemsAction": map[string]any{
								"continuationItems": []any{
									map[string]any{
										"richItemRenderer": map[string]any{
											"content": map[string]any{
												"videoRenderer": map[string]any{
													"videoId":    "vimEditor91",
													"title":      map[string]any{"simpleText": "El editor de 1991 que humilla a VS Code"},
													"ownerText":  map[string]any{"simpleText": "Gentleman Programming"},
													"lengthText": map[string]any{"simpleText": "21:10"},
												},
											},
										},
									},
									map[string]any{
										"continuationItemRenderer": map[string]any{
											"continuationEndpoint": map[string]any{
												"continuationCommand": map[string]any{"token": "cont-page-3"},
											},
										},
									},
								},
							},
						},
					},
				}
			} else {
				resp = map[string]any{
					"onResponseReceivedActions": []any{
						map[string]any{
							"appendContinuationItemsAction": map[string]any{
								"continuationItems": []any{
									map[string]any{
										"richItemRenderer": map[string]any{
											"content": map[string]any{
												"videoRenderer": map[string]any{
													"videoId":    "awsNews2026",
													"title":      map[string]any{"simpleText": "AWS acaba de hacer algo inesperado"},
													"ownerText":  map[string]any{"simpleText": "Midudev"},
													"lengthText": map[string]any{"simpleText": "11:40"},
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
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	direct := NewYTDLPCatalog(tmp, 5*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	direct.CookieJarPath = jarPath
	direct.FeedSize = 10
	direct.homeEndpoint = srv.URL + "/"
	direct.BrowseEndpoint = srv.URL + "/browse"
	direct.homeHTTPClient = srv.Client()

	h := NewHybridCatalog(nil, direct)
	h.HomeSignalsProvider = func(context.Context) (HomeSignals, error) {
		t.Fatal("HomeSignalsProvider must NOT override authenticated YouTube Home when cookies are active")
		return HomeSignals{}, nil
	}

	videos, err := h.Feed(context.Background(), model.TabHome)
	if err != nil {
		t.Fatalf("Feed(TabHome) error = %v", err)
	}
	if len(videos) != 3 {
		t.Fatalf("got %d videos, want 3 (initial 2 + continuation 1): %+v", len(videos), videos)
	}
	if videos[0].ID != "rustLinx123" || videos[0].Channel != "Antwny" || videos[0].ChannelID != "UCtech123" || videos[0].Duration != "14:22" {
		t.Errorf("unexpected lockupViewModel parse: %+v", videos[0])
	}
	if videos[1].ID != "zeldaBotw99" || videos[2].ID != "vimEditor91" {
		t.Errorf("unexpected videos[1..2]: %+v", videos[1:])
	}
	if gotAuthUser != "1" || gotPageID != "10999888" {
		t.Errorf("continuation headers AuthUser=%q PageId=%q, want 1 and 10999888", gotAuthUser, gotPageID)
	}
	if !strings.Contains(gotAuthHeader, "SAPISIDHASH ") || !strings.Contains(gotAuthHeader, "SAPISID1PHASH ") {
		t.Errorf("missing SAPISID auth hashes in header: %q", gotAuthHeader)
	}

	// FeedMore must continue authenticated YouTube Home pagination.
	more, err := h.FeedMore(context.Background(), model.TabHome, []string{"rustLinx123", "zeldaBotw99", "vimEditor91"})
	if err != nil {
		t.Fatalf("FeedMore(TabHome) error = %v", err)
	}
	if len(more) != 1 || more[0].ID != "awsNews2026" {
		t.Fatalf("FeedMore got %+v, want awsNews2026", more)
	}
}

func TestAuthenticatedHomeChipsAndUnifiedSessionAcrossMusicAndSubs(t *testing.T) {
	tmp := t.TempDir()
	jarPath := filepath.Join(tmp, "cookies.txt")
	cookieData := ".youtube.com\tTRUE\t/\tTRUE\t2147483647\tSAPISID\tsapisid-val\n" +
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-1PAPISID\tp1-val\n"
	if err := os.WriteFile(jarPath, []byte(cookieData), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotMusicAuthUser, gotChipAuthUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			initData := map[string]any{
				"contents": map[string]any{
					"twoColumnBrowseResultsRenderer": map[string]any{
						"tabs": []any{
							map[string]any{
								"tabRenderer": map[string]any{
									"content": map[string]any{
										"richGridRenderer": map[string]any{
											"header": map[string]any{
												"feedFilterChipBarRenderer": map[string]any{
													"contents": []any{
														map[string]any{"chipCloudChipRenderer": map[string]any{
															"text":               map[string]any{"simpleText": "All"},
															"navigationEndpoint": map[string]any{"continuationCommand": map[string]any{"token": "tok-all"}},
														}},
														map[string]any{"chipCloudChipRenderer": map[string]any{
															"text":               map[string]any{"simpleText": "Gaming"},
															"navigationEndpoint": map[string]any{"continuationCommand": map[string]any{"token": "tok-gaming"}},
														}},
														map[string]any{"chipCloudChipRenderer": map[string]any{
															"text":               map[string]any{"simpleText": "Software Development"},
															"navigationEndpoint": map[string]any{"continuationCommand": map[string]any{"token": "tok-dev"}},
														}},
													},
												},
											},
											"contents": []any{
												map[string]any{
													"richItemRenderer": map[string]any{
														"content": map[string]any{
															"videoRenderer": map[string]any{
																"videoId":   "homeVid0001",
																"title":     map[string]any{"simpleText": "Home Video"},
																"ownerText": map[string]any{"simpleText": "Chan"},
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
			raw, _ := json.Marshal(initData)
			_, _ = w.Write([]byte(`<script>ytcfg.set({"LOGGED_IN":true,"SESSION_INDEX":"1","INNERTUBE_CLIENT_VERSION":"2.20261214.00.00"});</script><script>var ytInitialData = ` + string(raw) + `;</script>`))
		case "/subs":
			initData := map[string]any{
				"contents": map[string]any{
					"videoRenderer": map[string]any{
						"videoId":   "subVid00001",
						"title":     map[string]any{"simpleText": "Subscribed Tech Video"},
						"ownerText": map[string]any{"simpleText": "Midudev"},
					},
				},
			}
			raw, _ := json.Marshal(initData)
			_, _ = w.Write([]byte(`<script>ytcfg.set({"LOGGED_IN":true,"SESSION_INDEX":"1"});</script><script>var ytInitialData = ` + string(raw) + `;</script>`))
		case "/browse":
			gotChipAuthUser = r.Header.Get("X-Goog-AuthUser")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"onResponseReceivedActions": []any{
					map[string]any{
						"reloadContinuationItemsCommand": map[string]any{
							"continuationItems": []any{
								map[string]any{
									"richItemRenderer": map[string]any{
										"content": map[string]any{
											"videoRenderer": map[string]any{
												"videoId":   "gameVid0001",
												"title":     map[string]any{"simpleText": "Zelda Speedrun"},
												"ownerText": map[string]any{"simpleText": "MR Games"},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		case "/music":
			gotMusicAuthUser = r.Header.Get("X-Goog-AuthUser")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contents": map[string]any{
					"musicResponsiveListItemRenderer": map[string]any{
						"playlistItemData": map[string]any{"videoId": "musVid00001"},
						"flexColumns": []any{
							map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Persiana Americana"}}}}},
							map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Soda Stereo"}}}}},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	direct := NewYTDLPCatalog(tmp, 5*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	direct.CookieJarPath = jarPath
	direct.homeEndpoint = srv.URL + "/"
	direct.subsEndpoint = srv.URL + "/subs"
	direct.BrowseEndpoint = srv.URL + "/browse"
	direct.musicEndpoint = srv.URL + "/music"
	direct.homeHTTPClient = srv.Client()
	direct.musicHTTPClient = srv.Client()

	h := NewHybridCatalog(nil, direct)

	// 1. Load Home -> discovers SESSION_INDEX=1 and dynamic chips (skipping "All").
	if _, err := h.Feed(context.Background(), model.TabHome); err != nil {
		t.Fatalf("Feed(TabHome) err = %v", err)
	}
	chips := h.HomeChips()
	if len(chips) != 2 || chips[0].Label != "Gaming" || chips[1].Label != "Software Development" {
		t.Fatalf("HomeChips = %+v, want [Gaming, Software Development]", chips)
	}

	// 2. FeedByChip uses SESSION_INDEX=1.
	chipVids, err := h.FeedByChip(context.Background(), chips[0].Token)
	if err != nil || len(chipVids) != 1 || chipVids[0].ID != "gameVid0001" {
		t.Fatalf("FeedByChip = %+v, err=%v", chipVids, err)
	}
	if gotChipAuthUser != "1" {
		t.Fatalf("FeedByChip X-Goog-AuthUser = %q, want 1", gotChipAuthUser)
	}

	// 3. YTMusic inherits SESSION_INDEX=1 discovered by Home.
	musVids, _, err := direct.fetchYTMusicHome(context.Background())
	if err != nil || len(musVids) != 1 || gotMusicAuthUser != "1" {
		t.Fatalf("fetchYTMusicHome vids=%+v authUser=%q err=%v", musVids, gotMusicAuthUser, err)
	}

	// 4. Subscriptions loads in pure Go without yt-dlp.
	subVids, err := h.Feed(context.Background(), model.TabSubscriptions)
	if err != nil || len(subVids) != 1 || subVids[0].ID != "subVid00001" {
		t.Fatalf("Feed(TabSubscriptions) = %+v, err=%v", subVids, err)
	}
}

func TestAuthenticatedYouTubeHome_RichShelfAndLockupMetadataClassification(t *testing.T) {
	tmp := t.TempDir()
	jarPath := filepath.Join(tmp, "cookies.txt")
	cookieData := ".youtube.com\tTRUE\t/\tTRUE\t2147483647\tSAPISID\tsapisid-val\n" +
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-1PAPISID\tp1-val\n"
	if err := os.WriteFile(jarPath, []byte(cookieData), 0o600); err != nil {
		t.Fatal(err)
	}

	makeLockup := func(id, title, channel string, metaParts ...string) map[string]any {
		parts := make([]any, 0, len(metaParts))
		for _, p := range metaParts {
			parts = append(parts, map[string]any{"text": map[string]any{"content": p}})
		}
		rows := []any{
			map[string]any{
				"metadataParts": []any{
					map[string]any{"text": map[string]any{"content": channel}},
				},
			},
		}
		if len(parts) > 0 {
			rows = append(rows, map[string]any{"metadataParts": parts})
		}
		return map[string]any{
			"richItemRenderer": map[string]any{
				"content": map[string]any{
					"lockupViewModel": map[string]any{
						"contentId":   id,
						"contentType": "LOCKUP_CONTENT_TYPE_VIDEO",
						"metadata": map[string]any{
							"lockupMetadataViewModel": map[string]any{
								"title": map[string]any{"content": title},
								"metadata": map[string]any{
									"contentMetadataViewModel": map[string]any{
										"metadataRows": rows,
									},
								},
							},
						},
					},
				},
			},
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		initData := map[string]any{
			"contents": map[string]any{
				"twoColumnBrowseResultsRenderer": map[string]any{
					"tabs": []any{
						map[string]any{
							"tabRenderer": map[string]any{
								"content": map[string]any{
									"richGridRenderer": map[string]any{
										"contents": []any{
											// 1. Valid "New to you" richShelfRenderer MUST keep videos.
											map[string]any{
												"richSectionRenderer": map[string]any{
													"content": map[string]any{
														"richShelfRenderer": map[string]any{
															"title": map[string]any{"simpleText": "New to you"},
															"contents": []any{
																map[string]any{
																	"richItemRenderer": map[string]any{
																		"content": map[string]any{
																			"videoRenderer": map[string]any{
																				"videoId":   "shelfVid001",
																				"title":     map[string]any{"simpleText": "Valid Shelf Video"},
																				"ownerText": map[string]any{"simpleText": "ShelfChan"},
																			},
																		},
																	},
																},
																makeLockup("shelfLkp002", "Valid Shelf Lockup", "LockupChan", "4.2K visualizaciones", "Emitido hace 5 días"),
															},
														},
													},
												},
											},
											// 2. Shorts richShelfRenderer by title MUST be skipped.
											map[string]any{
												"richSectionRenderer": map[string]any{
													"content": map[string]any{
														"richShelfRenderer": map[string]any{
															"title": map[string]any{"runs": []any{map[string]any{"text": "Shorts"}}},
															"contents": []any{
																map[string]any{
																	"richItemRenderer": map[string]any{
																		"content": map[string]any{
																			"videoRenderer": map[string]any{
																				"videoId":   "shortTitle1",
																				"title":     map[string]any{"simpleText": "Short By Title"},
																				"ownerText": map[string]any{"simpleText": "ShortChan"},
																			},
																		},
																	},
																},
															},
														},
													},
												},
											},
											// 3. Shorts richShelfRenderer by icon MUST be skipped.
											map[string]any{
												"richSectionRenderer": map[string]any{
													"content": map[string]any{
														"richShelfRenderer": map[string]any{
															"icon": map[string]any{"iconType": "YOUTUBE_SHORTS_BRAND_24"},
															"contents": []any{
																map[string]any{
																	"richItemRenderer": map[string]any{
																		"content": map[string]any{
																			"videoRenderer": map[string]any{
																				"videoId":   "shortIcon01",
																				"title":     map[string]any{"simpleText": "Short By Icon"},
																				"ownerText": map[string]any{"simpleText": "ShortChan"},
																			},
																		},
																	},
																},
															},
														},
													},
												},
											},
											// 4. Shorts richShelfRenderer by shortsLockupViewModel / /shorts/ URL MUST be skipped.
											map[string]any{
												"richSectionRenderer": map[string]any{
													"content": map[string]any{
														"richShelfRenderer": map[string]any{
															"title": map[string]any{"simpleText": "Trending"},
															"contents": []any{
																map[string]any{
																	"richItemRenderer": map[string]any{
																		"content": map[string]any{
																			"shortsLockupViewModel": map[string]any{
																				"entityId": "shorts-item-1",
																				"onTap": map[string]any{
																					"innertubeCommand": map[string]any{
																						"commandMetadata": map[string]any{
																							"webCommandMetadata": map[string]any{"url": "/shorts/shortUrl001"},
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
											// 5. Lockup metadata classification cases (omitted view count, Streamed, Premiere, watching).
											makeLockup("metaAgo0001", "No Views Relative Time", "TechChan", "2 hours ago"),
											makeLockup("metaStrm002", "Streamed Relative Time", "LiveChan", "Streamed 1 day ago"),
											makeLockup("metaPrem003", "Upcoming Premiere", "PremChan", "Premiere"),
											makeLockup("metaWtch004", "Live Concurrent Viewers", "NowChan", "1.4K watching"),
										},
									},
								},
							},
						},
					},
				},
			},
		}
		raw, _ := json.Marshal(initData)
		_, _ = w.Write([]byte(`<script>ytcfg.set({"LOGGED_IN":true,"SESSION_INDEX":"0"});</script><script>var ytInitialData = ` + string(raw) + `;</script>`))
	}))
	defer srv.Close()

	direct := NewYTDLPCatalog(tmp, 5*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	direct.SetCookieJar(jarPath)
	direct.homeEndpoint = srv.URL + "/"
	direct.homeHTTPClient = srv.Client()

	videos, err := direct.Feed(context.Background(), model.TabHome)
	if err != nil {
		t.Fatalf("Feed(TabHome) error = %v", err)
	}

	byID := make(map[string]model.Video, len(videos))
	for _, v := range videos {
		byID[v.ID] = v
	}

	for _, badID := range []string{"shortTitle1", "shortIcon01", "shortUrl001"} {
		if _, leaked := byID[badID]; leaked {
			t.Errorf("Shorts item %q leaked into Home feed", badID)
		}
	}

	wantMeta := []struct {
		id        string
		views     string
		published string
	}{
		{id: "shelfVid001", views: "", published: ""},
		{id: "shelfLkp002", views: "4.2K visualizaciones", published: "Emitido hace 5 días"},
		{id: "metaAgo0001", views: "", published: "2 hours ago"},
		{id: "metaStrm002", views: "", published: "Streamed 1 day ago"},
		{id: "metaPrem003", views: "", published: "Premiere"},
		{id: "metaWtch004", views: "1.4K watching", published: ""},
	}

	for _, wm := range wantMeta {
		got, ok := byID[wm.id]
		if !ok {
			t.Errorf("expected video %q in Home feed, got IDs %v", wm.id, videos)
			continue
		}
		if got.Views != wm.views || got.Published != wm.published {
			t.Errorf("video %q Views=%q Published=%q, want Views=%q Published=%q",
				wm.id, got.Views, got.Published, wm.views, wm.published)
		}
	}
}

func TestSetCookieJar_InvalidatesSessionsAndExternalCookieFingerprint(t *testing.T) {
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "cache")
	jarA := filepath.Join(tmp, "cookies_a.txt")
	jarB := filepath.Join(tmp, "cookies_b.txt")

	writeJar := func(path, sapisid, extra string) {
		t.Helper()
		content := "# Netscape HTTP Cookie File\n" +
			".youtube.com\tTRUE\t/\tTRUE\t2147483647\tSAPISID\t" + sapisid + "\n" +
			".youtube.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-1PAPISID\tp1-" + sapisid + "\n" +
			extra
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJar(jarA, "acctA", "")
	writeJar(jarB, "acctB", "")

	var activeSessionIdx atomic.Value
	activeSessionIdx.Store("1")
	var activeDelegatedID atomic.Value
	activeDelegatedID.Store("brand-acct-a")
	var activeVideoID atomic.Value
	activeVideoID.Store("vidAcctA001")
	var activeChipLabel atomic.Value
	activeChipLabel.Store("Gaming")

	var gotMusicAuthUser, gotMusicPageID string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			vidID := activeVideoID.Load().(string)
			chipLbl := activeChipLabel.Load().(string)
			sessIdx := activeSessionIdx.Load().(string)
			delegID := activeDelegatedID.Load().(string)

			var chipContents []any
			if chipLbl != "" {
				chipContents = []any{
					map[string]any{"chipCloudChipRenderer": map[string]any{
						"text":               map[string]any{"simpleText": chipLbl},
						"navigationEndpoint": map[string]any{"continuationCommand": map[string]any{"token": "tok-" + chipLbl}},
					}},
				}
			}
			initData := map[string]any{
				"contents": map[string]any{
					"twoColumnBrowseResultsRenderer": map[string]any{
						"tabs": []any{
							map[string]any{
								"tabRenderer": map[string]any{
									"content": map[string]any{
										"richGridRenderer": map[string]any{
											"header": map[string]any{
												"feedFilterChipBarRenderer": map[string]any{"contents": chipContents},
											},
											"contents": []any{
												map[string]any{
													"richItemRenderer": map[string]any{
														"content": map[string]any{
															"videoRenderer": map[string]any{
																"videoId":   vidID,
																"title":     map[string]any{"simpleText": "Title " + vidID},
																"ownerText": map[string]any{"simpleText": "Chan"},
															},
														},
													},
												},
												map[string]any{
													"continuationItemRenderer": map[string]any{
														"continuationEndpoint": map[string]any{
															"continuationCommand": map[string]any{"token": "cont-" + vidID},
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
			raw, _ := json.Marshal(initData)
			html := `<script>ytcfg.set({"LOGGED_IN":true,"SESSION_INDEX":"` + sessIdx + `","DELEGATED_SESSION_ID":"` + delegID + `"});</script><script>var ytInitialData = ` + string(raw) + `;</script>`
			_, _ = w.Write([]byte(html))
		case "/music":
			gotMusicAuthUser = r.Header.Get("X-Goog-AuthUser")
			gotMusicPageID = r.Header.Get("X-Goog-PageId")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"contents": map[string]any{
					"musicResponsiveListItemRenderer": map[string]any{
						"playlistItemData": map[string]any{"videoId": "musTrack001"},
						"flexColumns": []any{
							map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Song"}}}}},
							map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Artist"}}}}},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	direct := NewYTDLPCatalog(cacheDir, 5*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	direct.SetCookieJar(jarA)
	direct.FeedSize = 1
	direct.homeEndpoint = srv.URL + "/"
	direct.musicEndpoint = srv.URL + "/music"
	direct.homeHTTPClient = srv.Client()
	direct.musicHTTPClient = srv.Client()

	// 1. Load Account A Home -> populates accountSession (SESSION_INDEX=1, brand-acct-a), homeSession, homeChips, and feed_home.json.
	vidsA, err := direct.Feed(context.Background(), model.TabHome)
	if err != nil || len(vidsA) != 1 || vidsA[0].ID != "vidAcctA001" {
		t.Fatalf("Account A Feed(TabHome) = %+v, err=%v", vidsA, err)
	}
	if chips := direct.HomeChips(); len(chips) != 1 || chips[0].Label != "Gaming" {
		t.Fatalf("Account A HomeChips = %+v, want [Gaming]", chips)
	}
	if _, _, err := direct.fetchYTMusicHome(context.Background()); err != nil {
		t.Fatalf("Account A fetchYTMusicHome err = %v", err)
	}
	if gotMusicAuthUser != "1" || gotMusicPageID != "brand-acct-a" {
		t.Fatalf("Account A music headers AuthUser=%q PageId=%q, want 1 / brand-acct-a", gotMusicAuthUser, gotMusicPageID)
	}

	// 2. Switch to Account B via SetCookieJar -> must immediately clear accountSession, homeSession, homeChips, and bypass Account A warm cache.
	activeSessionIdx.Store("3")
	activeDelegatedID.Store("")
	activeVideoID.Store("vidAcctB002")
	activeChipLabel.Store("Rust")

	direct.SetCookieJar(jarB)

	if _, ok := direct.cachedAccountSession(); ok {
		t.Fatal("expected SetCookieJar to clear cachedAccountSession immediately")
	}
	if chips := direct.HomeChips(); len(chips) != 0 {
		t.Fatalf("expected SetCookieJar to clear HomeChips before next fetch, got %+v", chips)
	}
	if more, ok, err := direct.ContinueAuthHome(context.Background(), nil); ok || len(more) != 0 || err != nil {
		t.Fatalf("expected SetCookieJar to clear homeSession continuation, got more=%+v ok=%v err=%v", more, ok, err)
	}
	// Custom musicEndpoint without cached session falls back to SESSION_INDEX="0" and empty PageId (not Account A's "1" / "brand-acct-a").
	if _, _, err := direct.fetchYTMusicHome(context.Background()); err != nil {
		t.Fatalf("Account B pre-home fetchYTMusicHome err = %v", err)
	}
	if gotMusicAuthUser != "0" || gotMusicPageID != "" {
		t.Fatalf("expected Account A session not to leak after SetCookieJar, got AuthUser=%q PageId=%q", gotMusicAuthUser, gotMusicPageID)
	}

	// Feed(TabHome) must NOT serve Account A's warm feed_home.json; must fetch Account B's vidAcctB002.
	vidsB, err := direct.Feed(context.Background(), model.TabHome)
	if err != nil || len(vidsB) != 1 || vidsB[0].ID != "vidAcctB002" {
		t.Fatalf("Account B Feed(TabHome) = %+v, err=%v, want vidAcctB002", vidsB, err)
	}
	if chips := direct.HomeChips(); len(chips) != 1 || chips[0].Label != "Rust" {
		t.Fatalf("Account B HomeChips = %+v, want [Rust]", chips)
	}
	if sess, ok := direct.cachedAccountSession(); !ok || sess.sessionIndex != "3" {
		t.Fatalf("expected cachedAccountSession SESSION_INDEX=3, got %+v (ok=%v)", sess, ok)
	}

	// 3. External refresh of cookies_b.txt on disk (changing size/mtime without calling SetCookieJar) must invalidate cachedAccountSession.
	writeJar(jarB, "acctB", "# externally refreshed cookie jar\n")
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(jarB, future, future); err != nil {
		t.Fatal(err)
	}
	if sess, ok := direct.cachedAccountSession(); ok {
		t.Fatalf("expected external cookies.txt modification to invalidate cachedAccountSession, still got %+v", sess)
	}

	// 4. SetCookieJar bumps feedGeneration so an in-flight stale background revalidation cannot overwrite cache.
	genDir := filepath.Join(tmp, "gen_cache")
	started, gate := filepath.Join(tmp, "bg_started"), filepath.Join(tmp, "bg_gate")
	bgScript := "if [ ! -f " + shellQuote(started) + " ]; then\n" +
		"  touch " + shellQuote(started) + "\n" +
		"  while [ ! -f " + shellQuote(gate) + " ]; do sleep 0.01; done\n" +
		"  printf '{\"id\":\"staleBg0001\",\"title\":\"Stale BG\"}\\n'\n" +
		"fi\n"
	genCat := NewYTDLPCatalog(genDir, time.Minute, writeFakeYTDLP(t, tmp, bgScript))
	stalePath := filepath.Join(genDir, "feed_home.json")
	if err := writeHomeCacheFile(stalePath, homeCacheEnvelope{
		Videos:  []model.Video{{ID: "seedGuest01", Title: "Seed"}},
		AuthKey: guestHomeAuthKey,
	}); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stalePath, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := genCat.Feed(context.Background(), model.TabHome); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for background revalidation start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Calling SetCookieJar while background revalidation is in flight bumps feedGeneration.
	genCat.SetCookieJar(jarA)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	genCat.Wait()
	afterEnv, _, err := readHomeCacheFile(stalePath)
	if err != nil || len(afterEnv.Videos) != 1 || afterEnv.Videos[0].ID != "seedGuest01" {
		t.Fatalf("expected SetCookieJar feedGeneration bump to block stale background write, got %+v (err=%v)", afterEnv, err)
	}
}

func TestWarmCacheAuthenticatedHome_RestoresContinuationAndNeverPollutesWithSmartHome(t *testing.T) {
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "cache")
	jarPath := filepath.Join(tmp, "cookies.txt")
	cookieData := ".youtube.com\tTRUE\t/\tTRUE\t2147483647\tSAPISID\tsapisid-warm\n" +
		".youtube.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-1PAPISID\tp1-warm\n"
	if err := os.WriteFile(jarPath, []byte(cookieData), 0o600); err != nil {
		t.Fatal(err)
	}

	var homePageHits atomic.Int32
	var browseHits atomic.Int32
	var gotWarmAuthUser, gotWarmPageID string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			homePageHits.Add(1)
			initData := map[string]any{
				"contents": map[string]any{
					"twoColumnBrowseResultsRenderer": map[string]any{
						"tabs": []any{
							map[string]any{
								"tabRenderer": map[string]any{
									"content": map[string]any{
										"richGridRenderer": map[string]any{
											"header": map[string]any{
												"feedFilterChipBarRenderer": map[string]any{
													"contents": []any{
														map[string]any{"chipCloudChipRenderer": map[string]any{
															"text":               map[string]any{"simpleText": "Linux"},
															"navigationEndpoint": map[string]any{"continuationCommand": map[string]any{"token": "tok-linux"}},
														}},
													},
												},
											},
											"contents": []any{
												map[string]any{
													"richItemRenderer": map[string]any{
														"content": map[string]any{
															"videoRenderer": map[string]any{
																"videoId":   "authWarm001",
																"title":     map[string]any{"simpleText": "Authenticated Warm 1"},
																"ownerText": map[string]any{"simpleText": "LinuxChan"},
															},
														},
													},
												},
												map[string]any{
													"continuationItemRenderer": map[string]any{
														"continuationEndpoint": map[string]any{
															"continuationCommand": map[string]any{"token": "cont-warm-page2"},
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
			raw, _ := json.Marshal(initData)
			_, _ = w.Write([]byte(`<script>ytcfg.set({"LOGGED_IN":true,"SESSION_INDEX":"2","DELEGATED_SESSION_ID":"brand-222"});</script><script>var ytInitialData = ` + string(raw) + `;</script>`))
		case "/browse":
			browseHits.Add(1)
			gotWarmAuthUser = r.Header.Get("X-Goog-AuthUser")
			gotWarmPageID = r.Header.Get("X-Goog-PageId")
			// Return page 2 with NO further continuationItemRenderer (end of stream after page 2).
			_ = json.NewEncoder(w).Encode(map[string]any{
				"onResponseReceivedActions": []any{
					map[string]any{
						"appendContinuationItemsAction": map[string]any{
							"continuationItems": []any{
								map[string]any{
									"richItemRenderer": map[string]any{
										"content": map[string]any{
											"videoRenderer": map[string]any{
												"videoId":   "authWarm002",
												"title":     map[string]any{"simpleText": "Authenticated Warm 2"},
												"ownerText": map[string]any{"simpleText": "GoChan"},
											},
										},
									},
								},
							},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	guestBin := writeFakeYTDLP(t, tmp, `printf '{"id":"guestVid001","title":"Guest Discovery","channel":"GuestChan","duration":120}\n'`)

	// Step 1: Populate warm guest feed_home.json first.
	guestDirect := NewYTDLPCatalog(cacheDir, 10*time.Minute, guestBin)
	guestVids, err := guestDirect.Feed(context.Background(), model.TabHome)
	if err != nil || len(guestVids) != 1 || guestVids[0].ID != "guestVid001" {
		t.Fatalf("guest Feed(TabHome) = %+v, err=%v", guestVids, err)
	}

	// Step 2: Sign in on same cacheDir -> warm guest feed_home.json MUST be bypassed, fetching authWarm001.
	authDirect1 := NewYTDLPCatalog(cacheDir, 10*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	authDirect1.SetCookieJar(jarPath)
	authDirect1.FeedSize = 1
	authDirect1.homeEndpoint = srv.URL + "/"
	authDirect1.BrowseEndpoint = srv.URL + "/browse"
	authDirect1.homeHTTPClient = srv.Client()

	h1 := NewHybridCatalog(nil, authDirect1)
	vids1, err := h1.Feed(context.Background(), model.TabHome)
	if err != nil || len(vids1) != 1 || vids1[0].ID != "authWarm001" {
		t.Fatalf("authenticated Feed after guest cache = %+v, err=%v, want authWarm001", vids1, err)
	}
	if homePageHits.Load() != 1 {
		t.Fatalf("homePageHits = %d, want 1", homePageHits.Load())
	}

	// Step 3: Simulate warm restart (new YTDLPCatalog + HybridCatalog reading warm feed_home.json from disk).
	authDirect2 := NewYTDLPCatalog(cacheDir, 10*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	authDirect2.SetCookieJar(jarPath)
	authDirect2.FeedSize = 1
	authDirect2.homeEndpoint = srv.URL + "/"
	authDirect2.BrowseEndpoint = srv.URL + "/browse"
	authDirect2.homeHTTPClient = srv.Client()

	h2 := NewHybridCatalog(nil, authDirect2)
	h2.HomeSignalsProvider = func(context.Context) (HomeSignals, error) {
		t.Fatal("buildSmartHome (HomeSignalsProvider) must NEVER pollute authenticated Home or FeedMore")
		return HomeSignals{}, nil
	}

	warmVids, err := h2.Feed(context.Background(), model.TabHome)
	if err != nil || len(warmVids) != 1 || warmVids[0].ID != "authWarm001" {
		t.Fatalf("warm restart Feed(TabHome) = %+v, err=%v", warmVids, err)
	}
	if homePageHits.Load() != 1 {
		t.Fatalf("expected warm Feed(TabHome) to hit disk cache without HTTP fetch, homePageHits=%d", homePageHits.Load())
	}
	if chips := h2.HomeChips(); len(chips) != 1 || chips[0].Label != "Linux" {
		t.Fatalf("expected warm cache to restore HomeChips [Linux], got %+v", chips)
	}

	// Scrolling down after warm cache load must continue authenticated Home pagination via restored token + session!
	more, err := h2.FeedMore(context.Background(), model.TabHome, []string{"authWarm001"})
	if err != nil || len(more) != 1 || more[0].ID != "authWarm002" {
		t.Fatalf("warm FeedMore = %+v, err=%v, want [authWarm002]", more, err)
	}
	if gotWarmAuthUser != "2" || gotWarmPageID != "brand-222" {
		t.Fatalf("warm continuation headers AuthUser=%q PageId=%q, want 2 / brand-222", gotWarmAuthUser, gotWarmPageID)
	}

	// Scrolling down again at genuine end-of-stream must return empty cleanly without calling buildSmartHome!
	endMore, err := h2.FeedMore(context.Background(), model.TabHome, []string{"authWarm001", "authWarm002"})
	if err != nil || len(endMore) != 0 {
		t.Fatalf("end-of-stream FeedMore = %+v, err=%v, want empty nil", endMore, err)
	}

	// Step 4: Backward-compatible fallback decoding when an older plain []model.Video feed_home.json is on disk.
	legacyDir := filepath.Join(tmp, "legacy_cache")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyRaw, _ := json.Marshal([]model.Video{
		{ID: "legacyPlain1", Title: "Legacy Plain Array Video", Channel: "OldChan", Duration: "05:00"},
	})
	if err := os.WriteFile(filepath.Join(legacyDir, "feed_home.json"), legacyRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	legacyDirect := NewYTDLPCatalog(legacyDir, 10*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	legacyDirect.SetCookieJar(jarPath)
	legacyDirect.FeedSize = 1
	legacyDirect.homeEndpoint = srv.URL + "/"
	legacyDirect.BrowseEndpoint = srv.URL + "/browse"
	legacyDirect.homeHTTPClient = srv.Client()

	hLegacy := NewHybridCatalog(nil, legacyDirect)
	hLegacy.HomeSignalsProvider = func(context.Context) (HomeSignals, error) {
		t.Fatal("FeedMore after legacy warm cache must NOT pollute authenticated Home with buildSmartHome")
		return HomeSignals{}, nil
	}

	legacyVids, err := hLegacy.Feed(context.Background(), model.TabHome)
	if err != nil || len(legacyVids) != 1 || legacyVids[0].ID != "legacyPlain1" {
		t.Fatalf("legacy plain array Feed(TabHome) = %+v, err=%v", legacyVids, err)
	}
	legacyMore, err := hLegacy.FeedMore(context.Background(), model.TabHome, []string{"legacyPlain1"})
	if err != nil {
		t.Fatalf("legacy FeedMore error = %v", err)
	}
	if len(legacyMore) > 0 && legacyMore[0].ID != "authWarm001" && legacyMore[0].ID != "authWarm002" {
		t.Fatalf("unexpected legacyMore items: %+v", legacyMore)
	}

	// Step 5: When auth actually fails on YouTube (loggedOut: true), FeedMore is allowed to fall back to buildSmartHome.
	loggedOutSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<script>ytcfg.set({"LOGGED_IN":false});</script>`))
	}))
	defer loggedOutSrv.Close()

	failedAuthDirect := NewYTDLPCatalog(filepath.Join(tmp, "failed_auth"), 10*time.Minute, writeFakeYTDLP(t, tmp, `exit 1`))
	failedAuthDirect.SetCookieJar(jarPath)
	failedAuthDirect.homeEndpoint = loggedOutSrv.URL + "/"
	failedAuthDirect.homeHTTPClient = loggedOutSrv.Client()

	var smartHomeFallbackCalled atomic.Bool
	hFailedAuth := NewHybridCatalog(nil, failedAuthDirect)
	hFailedAuth.HomeSignalsProvider = func(context.Context) (HomeSignals, error) {
		smartHomeFallbackCalled.Store(true)
		return HomeSignals{}, nil
	}
	_, _ = hFailedAuth.FeedMore(context.Background(), model.TabHome, nil)
	if !smartHomeFallbackCalled.Load() {
		t.Fatal("expected FeedMore to fall back to buildSmartHome when auth actually fails (LOGGED_IN:false)")
	}
}
