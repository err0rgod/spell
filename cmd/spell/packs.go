package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"spell/internal/spellbook"
)

const packsUsage = `Manage spellbook tool packs.

Usage:
  spell list                 list installed and available tools
  spell add <tool>...        download and install tool packs
  spell remove <tool>...     remove installed tool packs
  spell update [tool...]     reinstall installed packs from the source

Bootstrap packs (git and curl) are embedded in the spell binary and are always
available. Packs are verified against the manifest sha256 and schema version
before they are installed. After installation everything stays offline.
`

// defaultHTTPTimeout bounds pack downloads.
const defaultHTTPTimeout = 2 * time.Minute

func runPacks(ctx context.Context, action string, args []string, source string, jsonOut bool) error {
	switch action {
	case "list":
		return runList(ctx, jsonOut)
	case "add":
		return runAdd(ctx, args, source, jsonOut)
	case "remove", "rm":
		return runRemove(args)
	case "update":
		return runUpdate(ctx, args, source)
	default:
		return &exitCoder{err: fmt.Errorf("unknown pack command %q", action), code: 2}
	}
}

type listEntry struct {
	Tool      string `json:"tool"`
	Name      string `json:"name,omitempty"`
	Version   string `json:"version,omitempty"`
	Entries   int    `json:"entries,omitempty"`
	Bootstrap bool   `json:"bootstrap,omitempty"`
	Installed bool   `json:"installed"`
	Summary   string `json:"summary,omitempty"`
}

func runList(ctx context.Context, jsonOut bool) error {
	bootstrapTools := map[string]bool{}
	manifest, _ := spellbook.EmbeddedManifest()
	info := map[string]listEntry{}
	for _, p := range manifest.Packs {
		bootstrapTools[p.Tool] = p.Bootstrap
		info[p.Tool] = listEntry{Tool: p.Tool, Name: p.Name, Version: p.Version, Entries: p.Entries, Bootstrap: p.Bootstrap}
	}
	for _, id := range manifest.Bootstrap {
		bootstrapTools[id] = true
		if _, ok := info[id]; !ok {
			info[id] = listEntry{Tool: id, Bootstrap: true}
		}
	}
	installed, err := spellbook.InstalledPacks()
	if err != nil {
		return err
	}
	for _, p := range installed {
		e := info[p.Tool]
		e.Tool = p.Tool
		e.Name = p.Name
		e.Version = p.Version
		e.Entries = p.Entries
		e.Installed = true
		info[p.Tool] = e
	}
	var entries []listEntry
	for _, e := range info {
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Tool < entries[j].Tool })
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	installedCount := 0
	for _, e := range entries {
		state := "available"
		switch {
		case e.Bootstrap:
			state = "bootstrap"
			installedCount++
		case e.Installed:
			state = "installed"
			installedCount++
		}
		version := e.Version
		if version == "" {
			version = "-"
		}
		fmt.Printf("  %-12s %-10s %-18s %6d commands\n", e.Tool, state, version, e.Entries)
	}
	fmt.Printf("\n%d of %d tools ready. Install more with: spell add <tool>\n", installedCount, len(entries))
	return nil
}

func runAdd(ctx context.Context, tools []string, source string, jsonOut bool) error {
	if len(tools) == 0 {
		return &exitCoder{err: errors.New("spell add requires at least one tool, for example: spell add gh docker aws"), code: 2}
	}
	manifest, fetch, err := spellbook.OpenSource(ctx, source, nil)
	if err != nil {
		return fmt.Errorf("read pack source: %w", err)
	}
	installed, err := spellbook.InstalledPacks()
	if err != nil {
		return err
	}
	installedByTool := map[string]spellbook.InstalledPack{}
	for _, p := range installed {
		installedByTool[p.Tool] = p
	}
	bootstrapSet := map[string]bool{}
	for _, id := range manifest.Bootstrap {
		bootstrapSet[id] = true
	}
	type outcome struct {
		Tool    string `json:"tool"`
		Version string `json:"version"`
		Status  string `json:"status"`
		Message string `json:"message,omitempty"`
	}
	var outcomes []outcome
	failed := false
	for _, q := range tools {
		query := strings.TrimSpace(q)
		if query == "" {
			continue
		}
		p, ok := manifest.FindPack(query)
		if !ok {
			if p2, ok2 := manifest.FindPack(strings.ToLower(query)); ok2 {
				p, ok = p2, true
			}
		}
		if !ok {
			outcomes = append(outcomes, outcome{Tool: query, Status: "error", Message: "not found in the pack manifest"})
			failed = true
			continue
		}
		if bootstrapSet[p.Tool] {
			outcomes = append(outcomes, outcome{Tool: p.Tool, Version: p.Version, Status: "bootstrap", Message: "embedded in the binary; always available"})
			continue
		}
		if cur, ok := installedByTool[p.Tool]; ok && cur.SHA256 == p.SHA256 {
			outcomes = append(outcomes, outcome{Tool: p.Tool, Version: p.Version, Status: "up-to-date"})
			continue
		}
		data, err := fetch(p.File)
		if err != nil {
			outcomes = append(outcomes, outcome{Tool: p.Tool, Status: "error", Message: err.Error()})
			failed = true
			continue
		}
		if err := spellbook.InstallPack(ctx, p, data); err != nil {
			outcomes = append(outcomes, outcome{Tool: p.Tool, Status: "error", Message: err.Error()})
			failed = true
			continue
		}
		installedByTool[p.Tool] = spellbook.InstalledPack{PackInfo: p}
		outcomes = append(outcomes, outcome{Tool: p.Tool, Version: p.Version, Status: "installed"})
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(outcomes); err != nil {
			return err
		}
	} else {
		for _, o := range outcomes {
			line := fmt.Sprintf("  %-12s %-12s", o.Tool, o.Status)
			if o.Version != "" && o.Status == "installed" {
				line += " " + o.Version
			}
			if o.Message != "" {
				line += " " + o.Message
			}
			fmt.Println(line)
		}
	}
	if failed {
		return &exitCoder{err: errors.New("one or more packs could not be installed"), code: 1}
	}
	return nil
}

func runRemove(tools []string) error {
	if len(tools) == 0 {
		return &exitCoder{err: errors.New("spell remove requires at least one tool"), code: 2}
	}
	manifest, err := spellbook.EmbeddedManifest()
	if err != nil {
		manifest = spellbook.PackManifest{}
	}
	bootstrapSet := map[string]bool{}
	for _, id := range manifest.Bootstrap {
		bootstrapSet[id] = true
	}
	removedAny := false
	for _, q := range tools {
		tool := strings.ToLower(strings.TrimSpace(q))
		if tool == "" {
			continue
		}
		if p, ok := manifest.FindPack(tool); ok {
			tool = p.Tool
		}
		if bootstrapSet[tool] {
			fmt.Printf("  %-12s bootstrap pack is embedded in the binary and cannot be removed\n", tool)
			continue
		}
		removed, err := spellbook.RemovePack(tool)
		if err != nil {
			return err
		}
		if removed {
			fmt.Printf("  %-12s removed\n", tool)
			removedAny = true
		} else {
			fmt.Printf("  %-12s not installed\n", tool)
		}
	}
	_ = removedAny
	return nil
}

func runUpdate(ctx context.Context, tools []string, source string) error {
	installed, err := spellbook.InstalledPacks()
	if err != nil {
		return err
	}
	if len(installed) == 0 {
		fmt.Println("No installed packs to update. Bootstrap packs update with the spell binary.")
		return nil
	}
	targets := make([]string, 0, len(installed))
	installedSet := map[string]bool{}
	for _, p := range installed {
		installedSet[p.Tool] = true
	}
	if len(tools) == 0 {
		for _, p := range installed {
			targets = append(targets, p.Tool)
		}
	} else {
		for _, t := range tools {
			t = strings.ToLower(strings.TrimSpace(t))
			if installedSet[t] {
				targets = append(targets, t)
			} else {
				fmt.Printf("  %-12s not installed\n", t)
			}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	return runAdd(ctx, targets, source, false)
}
