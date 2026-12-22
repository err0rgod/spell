// Command capturegen runs the Refresh step of the new tool adapters against
// the locally installed binaries to generate committed fixtures. Temporary
// development helper; not part of the repository.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"spell/indexers/curl"
	"spell/indexers/docker"
	"spell/indexers/gh"
	"spell/indexers/kubectl"
	"spell/internal/spellbook"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "-debug" {
		debugParse()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "-dump" {
		dumpEntries(os.Args[2:])
		return
	}
	root := `D:\spell`
	jobs := []struct {
		name    string
		dir     string
		adapter spellbook.Adapter
	}{
		{"gh", root + `\indexers\gh\fixtures`, gh.New()},
		{"docker", root + `\indexers\docker\fixtures`, docker.New()},
		{"kubectl", root + `\indexers\kubectl\fixtures`, kubectl.New()},
		{"curl", root + `\indexers\curl\fixtures`, curl.New()},
	}
	failed := false
	for _, job := range jobs {
		refresher, ok := job.adapter.(spellbook.Refresher)
		if !ok {
			fmt.Printf("[%s] adapter does not implement Refresher\n", job.name)
			failed = true
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		start := time.Now()
		err := refresher.Refresh(ctx, job.dir, func(format string, args ...any) {
			fmt.Printf("["+job.name+"] "+format+"\n", args...)
		})
		cancel()
		if err != nil {
			fmt.Printf("[%s] FAILED in %s: %v\n", job.name, time.Since(start).Round(time.Second), err)
			failed = true
			continue
		}
		fmt.Printf("[%s] refreshed in %s\n", job.name, time.Since(start).Round(time.Second))
	}
	if failed {
		os.Exit(1)
	}
	for _, job := range jobs {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		result, err := job.adapter.Index(ctx, job.dir)
		cancel()
		if err != nil {
			fmt.Printf("[%s] Index FAILED: %v\n", job.name, err)
			failed = true
			continue
		}
		flags := 0
		examples := 0
		for _, entry := range result.Entries {
			flags += len(entry.Flags)
			examples += len(entry.Examples)
		}
		metaBytes, _ := os.ReadFile(job.dir + `\meta.json`)
		helpBytes, _ := os.ReadFile(job.dir + `\help.json`)
		fmt.Printf("[%s] entries=%d flags=%d examples=%d meta.json=%dB help.json=%dB version=%s\n",
			job.name, len(result.Entries), flags, examples, len(metaBytes), len(helpBytes), result.Tool.Version)
	}
	if failed {
		os.Exit(1)
	}
}

// dumpEntries prints the Index result for selected tool:path pairs as JSON
// for manual fixture review.
func dumpEntries(selectors []string) {
	root := `D:\spell`
	byTool := map[string]spellbook.Adapter{
		"gh":      gh.New(),
		"docker":  docker.New(),
		"kubectl": kubectl.New(),
		"curl":    curl.New(),
	}
	for _, sel := range selectors {
		parts := strings.SplitN(sel, ":", 2)
		if len(parts) != 2 {
			continue
		}
		adapter, ok := byTool[parts[0]]
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		result, err := adapter.Index(ctx, root+`\indexers\`+parts[0]+`\fixtures`)
		cancel()
		if err != nil {
			fmt.Printf("[%s] Index error: %v\n", parts[0], err)
			continue
		}
		for _, entry := range result.Entries {
			if entry.PathString() != parts[1] {
				continue
			}
			out, _ := json.MarshalIndent(entry, "", "  ")
			fmt.Printf("==== %s ====\n%s\n", entry.ID, out)
		}
	}
}

// debugParse prints parsed field counts for a few representative help texts
// to diagnose fixture parsing.
func debugParse() {
	texts := map[string]string{}
	data, err := os.ReadFile(`D:\spell\indexers\gh\fixtures\help.json`)
	if err == nil {
		var m map[string]string
		if json.Unmarshal(data, &m) == nil {
			for k, v := range m {
				texts["gh:"+k] = v
			}
		}
	}
	data, err = os.ReadFile(`D:\spell\indexers\docker\fixtures\help.json`)
	if err == nil {
		var m map[string]string
		if json.Unmarshal(data, &m) == nil {
			for k, v := range m {
				texts["docker:"+k] = v
			}
		}
	}
	for _, key := range []string{"gh:", "gh:pr merge", "gh:api", "docker:ai"} {
		text, ok := texts[key]
		if !ok {
			fmt.Printf("%s: MISSING\n", key)
			continue
		}
		fmt.Printf("%s: hasEXAMPLES=%v has$=%v len=%d\n", key,
			strings.Contains(text, "EXAMPLES"), strings.Contains(text, "$ "), len(text))
		if strings.Contains(text, "EXAMPLES") {
			idx := strings.Index(text, "EXAMPLES")
			end := idx + 300
			if end > len(text) {
				end = len(text)
			}
			fmt.Printf("---- around EXAMPLES ----\n%s\n---- end ----\n", text[idx:end])
		}
	}
}
