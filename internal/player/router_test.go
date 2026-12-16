package player

import (
	"context"
	"testing"
	"time"

	"github.com/e12jassir/iutui/internal/model"
)

func TestRouterEngineSwitchesBetweenLocalAndRemote(t *testing.T) {
	local := NewFakeEngine()
	remote := NewFakeEngine()
	router := NewRouterEngine(local)
	defer router.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub := router.Subscribe(ctx)

	v1 := model.Video{ID: "vid1", Title: "Local Song"}
	if err := router.Play(ctx, v1, "audio"); err != nil {
		t.Fatalf("local Play error = %v", err)
	}
	if router.IsRemote() {
		t.Fatalf("expected IsRemote() == false initially")
	}
	if local.Status().Title != "Local Song" {
		t.Fatalf("local title = %q, want Local Song", local.Status().Title)
	}

	// Switch to remote
	router.SetRemote(remote)
	if !router.IsRemote() {
		t.Fatalf("expected IsRemote() == true after SetRemote")
	}
	v2 := model.Video{ID: "vid2", Title: "TV Movie"}
	if err := router.Play(ctx, v2, "video"); err != nil {
		t.Fatalf("remote Play error = %v", err)
	}
	if remote.Status().Title != "TV Movie" {
		t.Fatalf("remote title = %q, want TV Movie", remote.Status().Title)
	}

	// Verify subscriber receives remote status
	deadline := time.After(500 * time.Millisecond)
	gotTV := false
	for !gotTV {
		select {
		case st := <-sub:
			if st.Title == "TV Movie" {
				gotTV = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for routed remote status")
		}
	}

	// Switch back to local
	router.SetRemote(nil)
	if router.IsRemote() {
		t.Fatalf("expected IsRemote() == false after SetRemote(nil)")
	}
}
