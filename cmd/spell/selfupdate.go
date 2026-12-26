package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"spell/internal/selfupdate"
	"spell/internal/spellbook"
)

// updateMode selects how a Spell binary update is compared with the current
// version.
type updateMode int

const (
	// updateAutomatic updates only when the resolved target is newer.
	updateAutomatic updateMode = iota
	// updateUpgrade requires the target to be newer or equal to the current
	// version.
	updateUpgrade
	// updateDowngrade requires an explicit older target.
	updateDowngrade
)

const (
	selfUpdateUpdated = "updated"
	selfUpdateCurrent = "current"
)

// selfUpdateRequest describes one binary self-update attempt.
type selfUpdateRequest struct {
	Source         string
	Target         string
	Mode           updateMode
	CurrentVersion string
	Progress       func(format string, args ...any)
}

// selfUpdateResult reports what the binary self-update did.
type selfUpdateResult struct {
	Action      string
	Current     string
	Target      string
	ReleaseBase string
}

// selfUpdateFunc is replaceable in tests.
type selfUpdateFunc func(ctx context.Context, req selfUpdateRequest) (selfUpdateResult, error)

// runUpdateCommand updates the Spell binary when using an HTTP release source
// and refreshes installed packs. It is the CLI entry point for "spell update".
func runUpdateCommand(ctx context.Context, tools []string, cfg *cliConfig, source string) error {
	return runUpdateCommandWith(ctx, tools, cfg, source, performSelfUpdate)
}

func runUpdateCommandWith(ctx context.Context, tools []string, cfg *cliConfig, source string, update selfUpdateFunc) error {
	if cfg == nil {
		cfg = &cliConfig{}
	}
	mode, target, err := updateModeForConfig(cfg)
	if err != nil {
		return &exitCoder{err: err, code: 2}
	}
	effectiveSource := strings.TrimSpace(source)
	if effectiveSource == "" {
		effectiveSource = strings.TrimSpace(os.Getenv("SPELL_PACKS_URL"))
	}
	if effectiveSource == "" {
		effectiveSource = spellbook.DefaultPacksURL
	}
	explicit := cfg.upgrade || cfg.downgrade || strings.TrimSpace(cfg.toVersion) != ""
	packSource := effectiveSource
	if !selfupdate.IsHTTP(effectiveSource) {
		if explicit {
			return &exitCoder{err: errors.New("binary self-update requires an HTTP release source, not a local pack source"), code: 2}
		}
		fmt.Println("Skipping Spell binary update for local pack source.")
	} else {
		if update == nil {
			update = performSelfUpdate
		}
		progress := func(format string, args ...any) {
			fmt.Printf(format+"\n", args...)
		}
		res, err := update(ctx, selfUpdateRequest{
			Source:         effectiveSource,
			Target:         target,
			Mode:           mode,
			CurrentVersion: version,
			Progress:       progress,
		})
		if err != nil {
			return err
		}
		if strings.TrimSpace(res.ReleaseBase) != "" {
			packSource = res.ReleaseBase
		}
		switch res.Action {
		case selfUpdateUpdated:
			fmt.Printf("Updated spell to %s.\n", res.Target)
		case selfUpdateCurrent:
			if mode == updateDowngrade {
				fmt.Printf("spell is already at %s.\n", res.Current)
			} else {
				fmt.Printf("spell is already up to date (%s).\n", res.Current)
			}
		}
	}
	return runUpdate(ctx, tools, packSource)
}

// updateModeForConfig validates update-specific flags.
func updateModeForConfig(cfg *cliConfig) (updateMode, string, error) {
	to := strings.TrimSpace(cfg.toVersion)
	if cfg.upgrade && cfg.downgrade {
		return updateAutomatic, "", errors.New("use either --upgrade or --downgrade, not both")
	}
	if cfg.upgrade {
		if to != "" {
			tag, err := selfupdate.NormalizeTag(to)
			if err != nil {
				return updateAutomatic, "", err
			}
			to = tag
		}
		return updateUpgrade, to, nil
	}
	if cfg.downgrade {
		if to == "" {
			return updateAutomatic, "", errors.New("--downgrade requires --to vX.Y.Z")
		}
		tag, err := selfupdate.NormalizeTag(to)
		if err != nil {
			return updateAutomatic, "", err
		}
		return updateDowngrade, tag, nil
	}
	if to != "" {
		return updateAutomatic, "", errors.New("--to requires --upgrade or --downgrade")
	}
	return updateAutomatic, "", nil
}

// selfUpdateReplaceFunc installs binary at executablePath for goos. It is a
// parameter of performSelfUpdateWith so tests can observe replacement without
// overwriting the test executable.
type selfUpdateReplaceFunc func(executablePath string, binary []byte, goos string) error

// performSelfUpdate resolves, verifies, extracts, and replaces the running
// executable according to req.
func performSelfUpdate(ctx context.Context, req selfUpdateRequest) (selfUpdateResult, error) {
	executable, err := os.Executable()
	if err != nil {
		return selfUpdateResult{}, fmt.Errorf("locate running spell executable: %w", err)
	}
	return performSelfUpdateWith(ctx, req, executable, selfupdate.Replace)
}

// performSelfUpdateWith is performSelfUpdate with injectable executable path
// and replacement operation. Tests use it to run the full resolve, decision,
// download, extract, and replace flow against an HTTP release server.
func performSelfUpdateWith(ctx context.Context, req selfUpdateRequest, executablePath string, replace selfUpdateReplaceFunc) (selfUpdateResult, error) {
	plan, err := selfupdate.Resolve(ctx, req.Source, req.Target, runtime.GOOS, runtime.GOARCH, nil)
	if err != nil {
		return selfUpdateResult{}, fmt.Errorf("resolve spell release: %w", err)
	}
	current := strings.TrimSpace(req.CurrentVersion)
	if current == "" {
		current = version
	}
	target := plan.Target
	res := selfUpdateResult{Current: current, Target: target, ReleaseBase: plan.ReleaseBase}
	action, err := selfUpdateDecision(req.Mode, target, current)
	if err != nil {
		return res, err
	}
	if action == selfUpdateCurrent {
		res.Action = selfUpdateCurrent
		return res, nil
	}

	if req.Progress != nil {
		req.Progress("Updating spell %s -> %s...", current, target)
	}
	archive, err := selfupdate.Download(ctx, plan, nil)
	if err != nil {
		return res, fmt.Errorf("download spell %s: %w", target, err)
	}
	binary, err := selfupdate.Extract(archive, runtime.GOOS)
	if err != nil {
		return res, fmt.Errorf("extract spell %s: %w", target, err)
	}
	if strings.TrimSpace(executablePath) == "" {
		return res, errors.New("locate running spell executable: executable path is empty")
	}
	if replace == nil {
		replace = selfupdate.Replace
	}
	if err := replace(executablePath, binary, runtime.GOOS); err != nil {
		return res, err
	}
	res.Action = selfUpdateUpdated
	return res, nil
}

// selfUpdateDecision returns selfUpdateUpdated when the binary should be
// replaced, selfUpdateCurrent when it is already at the requested version, or
// an error when the requested direction conflicts with the update mode.
func selfUpdateDecision(mode updateMode, target, current string) (string, error) {
	cmp := selfupdate.CompareVersions(target, current)
	switch mode {
	case updateUpgrade:
		if cmp < 0 {
			return "", fmt.Errorf("target %s is older than installed %s; use --downgrade --to %s", target, current, target)
		}
		if cmp == 0 {
			return selfUpdateCurrent, nil
		}
		return selfUpdateUpdated, nil
	case updateDowngrade:
		if cmp > 0 {
			return "", fmt.Errorf("target %s is newer than installed %s; use --upgrade --to %s", target, current, target)
		}
		if cmp == 0 {
			return selfUpdateCurrent, nil
		}
		return selfUpdateUpdated, nil
	default:
		if cmp <= 0 {
			return selfUpdateCurrent, nil
		}
		return selfUpdateUpdated, nil
	}
}
