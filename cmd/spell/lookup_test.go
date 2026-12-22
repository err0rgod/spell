package main

import (
	"testing"

	"spell/spellbookdata"
)

func TestAvailablePackForMatchesManifestNamesAndAliases(t *testing.T) {
	if len(spellbookdata.Manifest) == 0 {
		t.Skip("embedded pack manifest is empty in this build")
	}
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"gh", "gh", true},
		{"GH", "gh", true},
		{"aws", "awscli", true},
		{"awscli", "awscli", true},
		{"cf", "cloudflare", true},
		{"cloudflare", "cloudflare", true},
		{"fly", "flyctl", true},
		{"docker", "docker", true},
		{"git", "git", true},
		{"undo", "", false},
		{"how", "", false},
		{"frobnicate", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := availablePackFor(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("availablePackFor(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
