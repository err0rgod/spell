package awscli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"spell/internal/helptext"
)

// defaultBotocoreData is the local botocore data tree Refresh uses when
// SPELL_BOTOCORE_DATA is not set. It reflects the machine the committed
// fixture was generated on; other environments must set the override.
const defaultBotocoreData = `C:\Users\ndgam\AppData\Local\Programs\Python\Python313\Lib\site-packages\botocore\data`

// defaultBotocoreVersion is the botocore version of the committed fixture.
const defaultBotocoreVersion = "1.44.18"

// envBotocoreData and envBotocoreVersion let Refresh run against any botocore
// installation without code changes.
const (
	envBotocoreData    = "SPELL_BOTOCORE_DATA"
	envBotocoreVersion = "SPELL_BOTOCORE_VERSION"
)

// awsVersionTimeout bounds the aws --version probe.
const awsVersionTimeout = 15 * time.Second

// fixtureSourceRef pins the upstream source the committed fixture was pruned
// from.
const fixtureSourceRef = "https://github.com/boto/botocore/tree/v1.44.18/botocore/data"

// fixtureNotes documents the deliberate deviations from the raw AWS CLI
// global option surface. Every deviation was verified against the installed
// AWS CLI 2.43.2.
const fixtureNotes = "Global options follow the documented AWS CLI 2.43.2 set. " +
	"--cli-pager, --paginate, and --no-cli-binary-format do not exist in this CLI version and are omitted. " +
	"--max-items and --page-size are recorded only for paginated operations, which is the only place the CLI accepts them. " +
	"--dry-run appears as a per-operation parameter wherever the API supports it. " +
	"Operation entries carry a compact global subset to bound database size; service entries carry the full set."

// Refresh regenerates the pruned fixture from a local botocore data tree and
// rewrites meta.json with the detected versions. The botocore directory comes
// from SPELL_BOTOCORE_DATA (default: the path recorded in code), the botocore
// version is probed from the installed dist-info metadata or
// SPELL_BOTOCORE_VERSION, and the AWS CLI version comes from aws --version.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	botocoreDir := os.Getenv(envBotocoreData)
	if botocoreDir == "" {
		botocoreDir = defaultBotocoreData
	}
	if info, err := os.Stat(botocoreDir); err != nil || !info.IsDir() {
		return fmt.Errorf("awscli: botocore data dir %s not found (set %s)", botocoreDir, envBotocoreData)
	}
	// Preserve previous versions when a probe fails, so a refresh never
	// loses provenance it still holds.
	previous, _ := LoadFixtureMeta(fixtureDir)

	botocoreVersion := os.Getenv(envBotocoreVersion)
	if botocoreVersion == "" {
		botocoreVersion = probeBotocoreVersion(botocoreDir)
	}
	if botocoreVersion == "" {
		botocoreVersion = previous.BotocoreVersion
		logf("awscli: botocore version probe failed, keeping %s", botocoreVersion)
	}
	cliVersion := probeAWSCliVersion(ctx)
	if cliVersion == "" {
		cliVersion = previous.AWSCliVersion
		logf("awscli: aws --version probe failed, keeping %s", cliVersion)
	}
	version := botocoreVersion
	if version == "" {
		version = cliVersion
	}

	logf("awscli: pruning botocore data from %s", botocoreDir)
	fixture, err := buildFixture(ctx, botocoreDir, logf)
	if err != nil {
		return err
	}
	meta := FixtureMeta{
		Tool:            toolID,
		Name:            toolName,
		Version:         version,
		BotocoreVersion: botocoreVersion,
		AWSCliVersion:   cliVersion,
		SourceRef:       pinnedSourceRef(botocoreVersion),
		Notes:           fixtureNotes,
	}
	if err := WriteFixtures(fixtureDir, meta, fixture); err != nil {
		return err
	}
	logf("awscli: wrote %d services", len(fixture.Services))
	return nil
}

// pinnedSourceRef returns a source reference pinned to the botocore version.
// Unknown versions fall back to the pinned reference of the committed
// fixture, keeping provenance conservative.
func pinnedSourceRef(botocoreVersion string) string {
	if botocoreVersion != "" && botocoreVersion != defaultBotocoreVersion {
		return fmt.Sprintf("https://github.com/boto/botocore/tree/v%s/botocore/data", botocoreVersion)
	}
	return fixtureSourceRef
}

// probeBotocoreVersion reads the version from the botocore dist-info
// metadata that sits next to the package in site-packages. It returns an
// empty string when the layout differs.
func probeBotocoreVersion(botocoreDir string) string {
	site := botocoreSiteRoot(botocoreDir)
	if site == "" {
		return ""
	}
	matches, err := filepath.Glob(filepath.Join(site, "botocore-*.dist-info", "METADATA"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	// A single installed botocore is the norm; sort so the choice is
	// deterministic if several are present.
	sort.Strings(matches)
	data, err := os.ReadFile(matches[0])
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "Version:"); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// probeAWSCliVersion runs aws --version and extracts the version number.
// The probe inherits the parent environment: the AWS CLI needs the user
// profile directory to start, and a minimal sanitized environment makes the
// PyInstaller launcher fail before printing anything. Neutral terminal
// variables are appended so no color or pager interferes. Failures return an
// empty string because the version is provenance metadata, not fixture
// content.
func probeAWSCliVersion(ctx context.Context) string {
	env := append(os.Environ(),
		"AWS_PAGER=",
		"PAGER=",
		"NO_COLOR=1",
		"CLICOLOR=0",
		"CLICOLOR_FORCE=0",
		"TERM=dumb",
		"CI=1",
	)
	text, _, err := helptext.RunCommand(ctx, []string{toolName, "--version"}, env, awsVersionTimeout)
	if err != nil {
		return ""
	}
	return versionFromProbe(text)
}

// versionFromProbe extracts the CLI version from aws --version output such
// as "aws-cli/2.43.2 Python/3.14.10 Windows/11". Only the canonical
// aws-cli/ field is accepted so error text can never leak into metadata.
func versionFromProbe(text string) string {
	for _, field := range strings.Fields(text) {
		if rest, ok := strings.CutPrefix(field, "aws-cli/"); ok && rest != "" {
			return rest
		}
	}
	return ""
}
