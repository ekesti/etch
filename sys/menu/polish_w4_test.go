package menu

import (
	"runtime"
	"sync/atomic"
	"testing"

	"ekesti.dev/etch/internal/os/host"
)

// TestSYS18MenuMutationAvoidsRecentStatsAndSpeechRelabels verifies SYS-18:
//  1. NewMenu with RoleOpenRecent invokes host.RecentMenuEntries OUTSIDE menuMu.
//  2. Unrelated Menu.Append/Insert/Remove mutations do NOT invoke RecentMenuEntries.
//  3. macOS Edit -> Speech submenu carries roleSpeechMenu so relabelMenus updates it.
func TestSYS18MenuMutationAvoidsRecentStatsAndSpeechRelabels(t *testing.T) {
	origRecent := host.RecentMenuEntries
	defer func() { host.RecentMenuEntries = origRecent }()

	var recentCalls atomic.Int32
	host.RecentMenuEntries = func() []host.MenuEntry {
		recentCalls.Add(1)
		// Prove menuMu is NOT held when RecentMenuEntries runs (would deadlock if held).
		menuMu.Lock()
		menuMu.Unlock()
		return []host.MenuEntry{{Label: "doc.txt"}}
	}

	m := NewMenu([]*MenuItem{
		{Label: "File", Submenu: []*MenuItem{{Role: RoleOpenRecent}}},
	})
	if got := recentCalls.Load(); got != 1 {
		t.Fatalf("NewMenu(RoleOpenRecent) recentCalls = %d, want 1", got)
	}

	// Unrelated Append/Insert/Remove must NOT call RecentMenuEntries.
	m.Append(&MenuItem{ID: "extra", Label: "Extra"})
	m.Insert(0, &MenuItem{ID: "first", Label: "First"})
	m.Remove("extra")
	if got := recentCalls.Load(); got != 1 {
		t.Fatalf("unrelated Append/Insert/Remove called RecentMenuEntries (%d times, want 1)", got)
	}

	// On macOS, RoleEditMenu includes Speech submenu with roleSpeechMenu + roleLabel.
	if runtime.GOOS == "darwin" {
		edit := NewMenu([]*MenuItem{{Role: RoleEditMenu}})
		foundSpeech := false
		walkMenu(edit, func(it *MenuItem) {
			if it.Role == roleSpeechMenu && it.roleLabel != "" && it.Label == it.roleLabel {
				foundSpeech = true
			}
		})
		if !foundSpeech {
			t.Fatal("macOS RoleEditMenu did not tag Speech submenu with roleSpeechMenu + roleLabel")
		}
	}
}
