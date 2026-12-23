package i18nicu

import (
	"strings"
	"testing"
)

func TestParseMessageAndTrimPluralBranches(t *testing.T) {
	t.Parallel()
	pm, err := ParseMessage("{count, plural, =0 {No words} one {# word} other {{total} words}}")
	if err != nil {
		t.Fatalf("ParseMessage plural: %v", err)
	}
	if len(pm.Args) != 2 || pm.Args[0].Name != "count" || pm.Args[0].Type != ArgInt || pm.Args[1].Name != "total" || pm.Args[1].Type != ArgString {
		t.Fatalf("unexpected plural args: %+v", pm.Args)
	}

	trimmed, err := TrimPluralBranches("{count, plural, =0 {Zero} one {# item} other {# items}}", "zh-Hans")
	if err != nil {
		t.Fatalf("TrimPluralBranches: %v", err)
	}
	if strings.Contains(trimmed, "one {") || !strings.Contains(trimmed, "=0 {Zero}") || !strings.Contains(trimmed, "other {# items}") {
		t.Fatalf("unexpected TrimPluralBranches output: %q", trimmed)
	}

	// Apostrophe inside English contractions must not swallow following placeholders.
	if _, err := ParseMessage("{count, plural, one {1 file couldn't be loaded.} other {{count} files couldn't be loaded.}}"); err != nil {
		t.Fatalf("apostrophe in contraction failed: %v", err)
	}
	// '#' outside plural is literal.
	if tagMsg, err := ParseMessage("Create #{tag}"); err != nil || len(tagMsg.Nodes) != 2 || tagMsg.Nodes[0].Text != "Create #" {
		t.Fatalf("literal # outside plural failed: %+v, err=%v", tagMsg, err)
	}
}

func TestSYS23SelectorValidationNestedPoundAndApostropheRoundtrip(t *testing.T) {
	t.Parallel()

	// 1. Reject malicious/invalid plural selectors, duplicate selectors, duplicate offset, and plural+select arg conflicts.
	badInputs := []string{
		"{n, plural, =1:panic(1);default {boom} other {#}}",
		"{n, plural, bogus {#} other {#}}",
		"{n, plural, one {#} one {#} other {#}}",
		"{n, select, a {A} a {B} other {C}}",
		"{n, plural, offset:1 offset:2 one {#} other {#}}",
		"{n, plural, one {#} offset:1 other {#}}",
		"{x, plural, one {#} other {#}} {x, select, a {A} other {B}}",
	}
	for _, raw := range badInputs {
		if _, err := ParseMessage(raw); err == nil {
			t.Errorf("ParseMessage(%q) unexpectedly succeeded", raw)
		}
	}

	// 2. NodePlural + NodeArg sharing a name must remain valid.
	pmShared, err := ParseMessage("{count, plural, one {1 file} other {{count} files}}")
	if err != nil || len(pmShared.Args) != 1 || pmShared.Args[0].Type != ArgInt {
		t.Fatalf("shared plural+arg failed: pm=%+v err=%v", pmShared, err)
	}

	// 3. Nested select inside plural preserves NodePound on parse and TrimPluralBranches roundtrip.
	nested := "{count, plural, one {{gender, select, female {She has # item} other {They have # item}}} other {{gender, select, female {She has # items} other {They have # items}}}}"
	pmNested, err := ParseMessage(nested)
	if err != nil {
		t.Fatalf("ParseMessage nested select-in-plural: %v", err)
	}
	hasPound := false
	for _, br := range pmNested.Nodes[0].Branches {
		for _, n := range br.Nodes {
			if n.Kind == NodeSelect {
				for _, sbr := range n.Branches {
					for _, sn := range sbr.Nodes {
						if sn.Kind == NodePound {
							hasPound = true
						}
					}
				}
			}
		}
	}
	if !hasPound {
		t.Fatal("expected NodePound inside select nested in plural")
	}
	trimmedNested, err := TrimPluralBranches(nested, "en")
	if err != nil {
		t.Fatalf("TrimPluralBranches nested: %v", err)
	}
	if strings.Contains(trimmedNested, "'#'") || !strings.Contains(trimmedNested, "She has # item") {
		t.Fatalf("TrimPluralBranches escaped # inside nested select-in-plural: %q", trimmedNested)
	}

	// 4. Apostrophe and special-character escaping roundtrips cleanly for '',
	// trailing ' before '{'/'#'/'}', literal ' after special, and adjacent specials.
	roundtrips := []struct {
		raw      string
		wantLit  string
		wantArgs int
	}{
		{"a''''b", "a''b", 0},
		{"it''{name}", "it'", 1},
		{"{n, plural, one {users''} other {#}}", "", 1},
		{"{n, plural, one {count ''#} other {#}}", "", 1},
		{"'{'''a {name}", "{'a ", 1},
		{"{n, plural, one {'{'''a} other {#}}", "", 1},
		{"'{{' {name}", "{{ ", 1},
		{"'{}' {name}", "{} ", 1},
		{"'''''{' {name}", "''{ ", 1},
		{"{n, plural, one {'##'} other {#}}", "", 1},
	}
	for _, tc := range roundtrips {
		pm1, err := ParseMessage(tc.raw)
		if err != nil {
			t.Fatalf("ParseMessage(%q): %v", tc.raw, err)
		}
		out, err := TrimPluralBranches(tc.raw, "en")
		if err != nil {
			t.Fatalf("TrimPluralBranches(%q): %v", tc.raw, err)
		}
		pm2, err := ParseMessage(out)
		if err != nil {
			t.Fatalf("re-parse TrimPluralBranches(%q) -> %q failed: %v", tc.raw, out, err)
		}
		if len(pm2.Args) != tc.wantArgs {
			t.Fatalf("roundtrip(%q -> %q) args=%d want %d", tc.raw, out, len(pm2.Args), tc.wantArgs)
		}
		if tc.wantLit != "" && (len(pm2.Nodes) == 0 || pm2.Nodes[0].Text != tc.wantLit) {
			t.Fatalf("roundtrip(%q -> %q) lit=%q want %q", tc.raw, out, pm2.Nodes[0].Text, tc.wantLit)
		}
		if len(pm1.Nodes) != len(pm2.Nodes) {
			t.Fatalf("roundtrip(%q -> %q) node count=%d want %d", tc.raw, out, len(pm2.Nodes), len(pm1.Nodes))
		}
		if pm1.Nodes[0].Kind == NodePlural {
			gotBranchLit := pm2.Nodes[0].Branches[0].Nodes[0].Text
			wantBranchLit := pm1.Nodes[0].Branches[0].Nodes[0].Text
			if gotBranchLit != wantBranchLit {
				t.Fatalf("roundtrip(%q -> %q) branch[0].lit=%q want %q", tc.raw, out, gotBranchLit, wantBranchLit)
			}
		}
	}
}
