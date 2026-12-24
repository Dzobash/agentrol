package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Inspect only trailer values and changed names. Never put either into an answer
// or the audit trail. The two revisions have already passed commitID.
func reviewEvidence(j *job) (string, error) {
	if !j.review() {
		return "", nil
	}
	if j.base == "" {
		return "stated only", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "--no-lazy-fetch"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
		out, err := cmd.Output()
		return string(out), err
	}
	failed := errors.New("Cannot inspect the review range safely.")
	for _, rev := range []string{j.base, j.head} {
		if _, err := git("rev-parse", "--verify", "--quiet", rev+"^{commit}"); err != nil {
			if ctx.Err() != nil {
				return "", failed
			}
			return "stated only", nil
		}
	}
	if _, err := git("merge-base", "--is-ancestor", j.base, j.head); err != nil {
		return "", errors.New("Use a base that is an ancestor of head.")
	}
	trailers, err := git("log", "--no-show-signature", "--format=%(trailers:key=Co-Authored-By,valueonly,unfold)", j.base+".."+j.head, "--")
	if err != nil {
		return "", failed
	}
	paths, err := git("diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--name-only", "-z", j.base, j.head, "--")
	if err != nil {
		return "", failed
	}
	return applyEvidence(j, trailers, paths), nil
}

func applyEvidence(j *job, trailers, paths string) string {
	source := "stated only"
	for line := range strings.SplitSeq(trailers, "\n") {
		for _, model := range policy.Models {
			_, address, ok := strings.Cut(model.Trailer, "<")
			if ok && strings.HasSuffix(strings.ToLower(strings.TrimSpace(line)), "<"+address) {
				j.authors = append(j.authors, model.Maker)
				source = "trailers and stated"
				break
			}
		}
	}
	if j.risk == "security" {
		return source
	}
	for path := range strings.SplitSeq(strings.ToLower(paths), "\x00") {
		name := filepath.Base(path)
		switch {
		case strings.HasPrefix(path, ".agents/hooks/"), strings.HasPrefix(path, ".githooks/"),
			strings.HasPrefix(path, "tools/t3-quota-mcp/"), path == "tools/check.py",
			path == ".claude/settings.json", path == ".codex/hooks.json", path == ".agents/hooks.json",
			path == ".vibe/hooks.toml", path == ".grok/hooks/quota-start.json", path == ".cursor/hooks.json":
			j.risk = "critical"
			return source
		case name == "agents.md", name == "claude.md", strings.HasPrefix(path, ".agents/"),
			strings.HasPrefix(path, ".claude/"), strings.HasPrefix(path, ".codex/"), strings.HasPrefix(path, ".vibe/"),
			strings.HasPrefix(path, ".grok/"), strings.HasPrefix(path, ".cursor/"),
			strings.HasPrefix(path, ".github/"), strings.HasPrefix(path, "ci/"), strings.Contains(path, "permission"),
			strings.Contains(path, "settings.json"), strings.Contains(path, "config.toml"), strings.Contains(path, "gitlab-ci"):
			if j.risk == "low" || j.risk == "normal" {
				j.risk = "high"
			}
		}
	}
	return source
}
