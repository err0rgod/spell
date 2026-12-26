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
  spell update               update Spell to the latest release and reinstall
                             all installed packs
  spell update --upgrade [--to TAG]
                             upgrade Spell to latest or a newer release, then
                             reinstall installed packs
  spell update --downgrade --to TAG
                             downgrade Spell to an older release, then
                             reinstall installed packs
  spell update [tool...]     update Spell and reinstall only listed packs

A local --source directory updates packs only and skips replacing the Spell
binary. Bootstrap packs (git and curl) are embedded and update with the binary.
Release archives are verified against SHA256SUMS.txt before replacement.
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
	manifest, _ := spellbook.EmbeddedManifest()
	info := map[string]listEntry{}
	for _, p := range manifest.Packs {
		info[p.Tool] = listEntry{Tool: p.Tool, Name: p.Name, Version: p.Version, Summary: p.Summary, Entries: p.Entries, Bootstrap: p.Bootstrap}
	}
	for _, id := range manifest.Bootstrap {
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
		if p.Summary != "" {
			e.Summary = p.Summary
		}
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
	// Bootstrap packs are embedded in the binary and must never be installed
	// as duplicates of the embedded copy.
	embedded, _ := spellbook.EmbeddedManifest()
	bootstrapSet := map[string]bool{}
	for _, id := range embedded.Bootstrap {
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
	embeddedBootstrap := map[string]bool{}
	for _, id := range manifest.Bootstrap {
		embeddedBootstrap[id] = true
	}
	for _, q := range tools {
		tool := strings.ToLower(strings.TrimSpace(q))
		if tool == "" {
			continue
		}
		if p, ok := manifest.FindPack(tool); ok {
			tool = p.Tool
		}
		if !spellbook.ValidToolID(tool) {
			return &exitCoder{err: fmt.Errorf("invalid tool name %q", q), code: 2}
		}
		removed, err := spellbook.RemovePack(tool)
		if err != nil {
			return err
		}
		if removed {
			fmt.Printf("  %-12s removed\n", tool)
		} else if embeddedBootstrap[tool] {
			fmt.Printf("  %-12s bootstrap pack is embedded in the binary and cannot be removed\n", tool)
		} else {
			fmt.Printf("  %-12s not installed\n", tool)
		}
	}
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
		embedded, _ := spellbook.EmbeddedManifest()
		for _, t := range tools {
			key := strings.ToLower(strings.TrimSpace(t))
			canonical := key
			if p, ok := embedded.FindPack(key); ok {
				canonical = p.Tool
			}
			if installedSet[canonical] {
				targets = append(targets, canonical)
			} else {
				fmt.Printf("  %-12s not installed\n", key)
			}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	return runAdd(ctx, targets, source, false)
}
