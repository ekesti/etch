package ctl

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type completeRequest struct {
	Args   []string `json:"args"`
	Prefix string   `json:"prefix"`
}

func (s *Server) handleComplete(args []string, rawArgs string) CompletionResult {
	req := completeRequest{}
	trimmed := strings.TrimSpace(rawArgs)
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
			req = completeRequest{Args: args}
		}
	} else if len(args) > 0 {
		// If rawArgs has trailing whitespace, treat all args as completed words and prefix="".
		if rawArgs != "" && (rawArgs[len(rawArgs)-1] == ' ' || rawArgs[len(rawArgs)-1] == '\t') {
			req.Args = args
		} else {
			req.Args = args[:len(args)-1]
			req.Prefix = args[len(args)-1]
		}
	}

	if len(req.Args) == 0 {
		return CompletionResult{
			Items:     filterCompletionItems(s.completeRootVerbs(), req.Prefix),
			Directive: "no_file_comp",
		}
	}

	verb := strings.ToLower(strings.TrimSpace(req.Args[0]))
	rest := req.Args[1:]

	// Dynamic runtime completions backed by live server state.
	switch verb {
	case "i18n":
		if len(rest) == 1 && strings.EqualFold(rest[0], "locale") {
			if items := s.completeLiveLocales(); len(items) > 0 {
				return CompletionResult{
					Items:     filterCompletionItems(items, req.Prefix),
					Directive: "no_file_comp",
				}
			}
		}
	case "env":
		if len(rest) == 1 && strings.EqualFold(rest[0], "locale") {
			if items := s.completeLiveLocales(); len(items) > 0 {
				return CompletionResult{
					Items:     filterCompletionItems(items, req.Prefix),
					Directive: "no_file_comp",
				}
			}
		}
	case "windows":
		if len(rest) == 2 && strings.EqualFold(rest[0], "focus") &&
			!strings.EqualFold(rest[1], "off") && !strings.EqualFold(rest[1], "auto") {
			items := []CompletionItem{
				{Value: "--os", Description: "Also activate and raise the OS window"},
			}
			return CompletionResult{
				Items:     filterCompletionItems(items, req.Prefix),
				Directive: "no_file_comp",
			}
		}
		if (len(rest) == 3 && strings.EqualFold(rest[0], "resize")) ||
			(len(rest) == 1 && (strings.EqualFold(rest[0], "select") || strings.EqualFold(rest[0], "focus"))) {
			items := s.completeLiveWindows()
			if len(rest) == 1 && strings.EqualFold(rest[0], "select") {
				items = append(items, CompletionItem{Value: "auto", Description: "Auto-track focused visible window"})
			}
			if len(rest) == 1 && strings.EqualFold(rest[0], "focus") {
				items = append(items,
					CompletionItem{Value: "off", Description: "Release simulated focus back to OS focus"},
					CompletionItem{Value: "auto", Description: "Release simulated focus back to OS focus"},
				)
			}
			if len(items) > 0 {
				return CompletionResult{
					Items:     filterCompletionItems(items, req.Prefix),
					Directive: "no_file_comp",
				}
			}
		}
	case "token":
		if len(rest) == 1 && (strings.EqualFold(rest[0], "get") || strings.EqualFold(rest[0], "set")) {
			if items := s.completeLiveTokens(); len(items) > 0 {
				return CompletionResult{
					Items:     filterCompletionItems(items, req.Prefix),
					Directive: "no_file_comp",
				}
			}
		}
	}

	// Static schema fallback from CommandSpec.
	if spec, ok := LookupSpec(verb); ok {
		if len(rest) == 0 && len(spec.Subcommands) > 0 {
			items := make([]CompletionItem, 0, len(spec.Subcommands))
			for _, sub := range spec.Subcommands {
				items = append(items, CompletionItem{Value: sub.Name, Description: sub.Summary})
			}
			return CompletionResult{
				Items:     filterCompletionItems(items, req.Prefix),
				Directive: "no_file_comp",
			}
		}
		if len(rest) == 1 {
			for _, sub := range spec.Subcommands {
				if strings.EqualFold(sub.Name, rest[0]) && len(sub.Args) > 0 {
					items := make([]CompletionItem, 0, len(sub.Args))
					for _, a := range sub.Args {
						items = append(items, CompletionItem{Value: a})
					}
					return CompletionResult{
						Items:     filterCompletionItems(items, req.Prefix),
						Directive: "no_file_comp",
					}
				}
			}
		}
	}
	return CompletionResult{Directive: "no_file_comp"}
}

func (s *Server) completeRootVerbs() []CompletionItem {
	seen := make(map[string]bool)
	var items []CompletionItem
	for _, spec := range canonicalCommandCatalog {
		seen[spec.Name] = true
		items = append(items, CompletionItem{
			Value:       spec.Name,
			Description: spec.Summary,
		})
	}
	for _, live := range s.listCommands() {
		if live == CmdComplete || seen[live] {
			continue
		}
		seen[live] = true
		items = append(items, CompletionItem{
			Value:       live,
			Description: "App-registered control command",
		})
	}
	return items
}

func (s *Server) completeLiveLocales() []CompletionItem {
	resp := s.execLine("i18n", 1)
	if !resp.OK || len(resp.Data) == 0 {
		return nil
	}
	var snap struct {
		SupportedLanguages []string `json:"supported_languages"`
		Catalogs           []struct {
			Languages []string `json:"languages"`
		} `json:"catalogs"`
	}
	if err := json.Unmarshal(resp.Data, &snap); err != nil {
		return nil
	}
	var seen []string
	var items []CompletionItem
	add := func(tag, desc string) {
		if tag == "" || slices.Contains(seen, tag) {
			return
		}
		seen = append(seen, tag)
		items = append(items, CompletionItem{Value: tag, Description: desc})
	}
	for _, lang := range snap.SupportedLanguages {
		add(lang, "Live app locale")
	}
	for _, cat := range snap.Catalogs {
		for _, lang := range cat.Languages {
			add(lang, "Catalog locale")
		}
	}
	if len(items) == 0 {
		return nil
	}
	add("en-XA", "Pseudo-accents & text expansion")
	add("ar-XB", "Pseudo-RTL bidirectional layout")
	add("reset", "Restore system locale")
	return items
}

func (s *Server) completeLiveWindows() []CompletionItem {
	resp := s.execLine("windows", 1)
	if !resp.OK || len(resp.Data) == 0 {
		return nil
	}
	var wins []struct {
		ID     int    `json:"id"`
		Title  string `json:"title"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	if err := json.Unmarshal(resp.Data, &wins); err != nil {
		return nil
	}
	items := make([]CompletionItem, 0, len(wins))
	for _, w := range wins {
		if w.ID <= 0 {
			continue
		}
		desc := fmt.Sprintf("%s (%dx%d)", w.Title, w.Width, w.Height)
		items = append(items, CompletionItem{
			Value:       strconv.Itoa(w.ID),
			Description: strings.TrimSpace(desc),
		})
	}
	return items
}

func (s *Server) completeLiveTokens() []CompletionItem {
	resp := s.execLine("token list", 1)
	if !resp.OK || len(resp.Data) == 0 {
		return nil
	}
	var snap struct {
		Colors []string `json:"colors"`
		Floats []string `json:"floats"`
	}
	if err := json.Unmarshal(resp.Data, &snap); err != nil {
		return nil
	}
	items := make([]CompletionItem, 0, len(snap.Colors)+len(snap.Floats))
	for _, c := range snap.Colors {
		items = append(items, CompletionItem{Value: c, Description: "Color token"})
	}
	for _, f := range snap.Floats {
		items = append(items, CompletionItem{Value: f, Description: "Float token"})
	}
	return items
}

func filterCompletionItems(items []CompletionItem, prefix string) []CompletionItem {
	if prefix == "" {
		return items
	}
	out := make([]CompletionItem, 0, len(items))
	for _, item := range items {
		if strings.HasPrefix(item.Value, prefix) {
			out = append(out, item)
		}
	}
	return out
}
