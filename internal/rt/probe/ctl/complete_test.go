package ctl

import (
	"slices"
	"testing"
)

func TestServerAndClientComplete(t *testing.T) {
	t.Parallel()
	srv, err := ListenWithOptions("127.0.0.1:0", nil, ServerOptions{
		DisableGlobals: true,
		Commands: map[string]RawCommandHandler{
			"custom-diag": func(_ []string, _ string) (any, error) {
				return map[string]bool{"ok": true}, nil
			},
			"i18n": func(_ []string, _ string) (any, error) {
				return map[string]any{"supported_languages": []string{"en", "ja", "ko"}}, nil
			},
			"windows": func(_ []string, _ string) (any, error) {
				return []map[string]any{{"id": 42, "title": "Main Window", "width": 1260, "height": 850}}, nil
			},
			"token": func(_ []string, _ string) (any, error) {
				return map[string]any{"colors": []string{"accent", "ink"}, "floats": []string{"radius"}}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	cl, err := Dial(srv.Addr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	// Root completions include custom registered verbs.
	rootRes, err := cl.Complete(nil, "")
	if err != nil {
		t.Fatalf("Complete(root): %v", err)
	}
	var vals []string
	for _, it := range rootRes.Items {
		vals = append(vals, it.Value)
	}
	for _, want := range []string{"status", "tree", "custom-diag"} {
		if !slices.Contains(vals, want) {
			t.Fatalf("root completion missing %q in %v", want, vals)
		}
	}

	// Live i18n locale completion merges supported languages + dev specials.
	locRes, err := cl.Complete([]string{"i18n", "locale"}, "")
	if err != nil {
		t.Fatalf("Complete(i18n locale): %v", err)
	}
	vals = nil
	for _, it := range locRes.Items {
		vals = append(vals, it.Value)
	}
	for _, want := range []string{"en", "ja", "ko", "en-XA", "ar-XB", "reset"} {
		if !slices.Contains(vals, want) {
			t.Fatalf("i18n locale completion missing %q in %v", want, vals)
		}
	}

	// Live window ID completion for windows resize <w> <h> [id].
	winRes, err := cl.Complete([]string{"windows", "resize", "1024", "720"}, "")
	if err != nil {
		t.Fatalf("Complete(windows resize): %v", err)
	}
	if len(winRes.Items) != 1 || winRes.Items[0].Value != "42" {
		t.Fatalf("windows completion = %+v, want ID 42", winRes.Items)
	}

	// Live window focus completions include window IDs + off/auto, and --os after <id>.
	focRes, err := cl.Complete([]string{"windows", "focus"}, "")
	if err != nil {
		t.Fatalf("Complete(windows focus): %v", err)
	}
	vals = nil
	for _, it := range focRes.Items {
		vals = append(vals, it.Value)
	}
	for _, want := range []string{"42", "off", "auto"} {
		if !slices.Contains(vals, want) {
			t.Fatalf("windows focus completion missing %q in %v", want, vals)
		}
	}
	focFlagRes, err := cl.Complete([]string{"windows", "focus", "42"}, "-")
	if err != nil {
		t.Fatalf("Complete(windows focus 42): %v", err)
	}
	if len(focFlagRes.Items) != 1 || focFlagRes.Items[0].Value != "--os" {
		t.Fatalf("windows focus flag completion = %+v, want --os", focFlagRes.Items)
	}

	// Live token name completion for token set <name>.
	tokRes, err := cl.Complete([]string{"token", "set"}, "a")
	if err != nil {
		t.Fatalf("Complete(token set): %v", err)
	}
	if len(tokRes.Items) != 1 || tokRes.Items[0].Value != "accent" {
		t.Fatalf("token completion = %+v, want accent", tokRes.Items)
	}

	// Static SubSpec fallback for probe overlay.
	ovRes, err := cl.Complete([]string{"probe", "overlay"}, "dam")
	if err != nil {
		t.Fatalf("Complete(probe overlay): %v", err)
	}
	if len(ovRes.Items) != 1 || ovRes.Items[0].Value != "damage" {
		t.Fatalf("probe overlay completion = %+v, want damage", ovRes.Items)
	}
}
