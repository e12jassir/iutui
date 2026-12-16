//go:build linux

package platform

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

type linuxSystem struct {
	notifyMu sync.Mutex
}

// NewSystem returns a Linux implementation of System using xdg-open,
// wl-copy/xclip, and notify-send.
func NewSystem() System {
	return &linuxSystem{}
}

func (s *linuxSystem) OpenURL(ctx context.Context, url string) error {
	return exec.CommandContext(ctx, "xdg-open", url).Run()
}

func (s *linuxSystem) CopyText(ctx context.Context, text string) error {
	var cmd *exec.Cmd

	switch {
	case os.Getenv("WAYLAND_DISPLAY") != "" && hasCmd("wl-copy"):
		cmd = exec.CommandContext(ctx, "wl-copy")
	case hasCmd("xclip"):
		cmd = exec.CommandContext(ctx, "xclip", "-selection", "clipboard")
	case hasCmd("wl-copy"):
		cmd = exec.CommandContext(ctx, "wl-copy")
	default:
		return fmt.Errorf("no clipboard utility found (wl-copy or xclip): %w", exec.ErrNotFound)
	}

	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func (s *linuxSystem) Notify(ctx context.Context, title, body string) error {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	tag := notifySyncTag(title, body)
	replaceID := notifyReplaceID(tag)
	return exec.CommandContext(
		ctx,
		"notify-send",
		"-a", "iutui",
		"-e",
		"-r", strconv.Itoa(replaceID),
		"-h", "string:x-canonical-private-synchronous:"+tag,
		title,
		body,
	).Run()
}

func notifyReplaceID(tag string) int {
	if tag == "iutui-download" {
		return 94722
	}
	return 94721
}

func notifySyncTag(title, body string) string {
	combined := strings.ToLower(title + " " + body)
	if strings.Contains(combined, "download") || strings.Contains(combined, "descarga") {
		return "iutui-download"
	}
	return "iutui-track"
}

func hasCmd(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
