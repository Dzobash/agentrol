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
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects"}, args...)...)
		// An empty GIT_ALLOW_PROTOCOL refuses every transport, so a partial clone can never
		// fetch missing objects over the network. It works on any Git since 2.6, where
		// --no-lazy-fetch needs 2.45. Local reads (rev-parse, merge-base, log, diff) use no transport.
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL="}
		out, err := cmd.Output()
		return string(out), err
	}
	failed := errors.New("Cannot inspect the review range safely.")
	same := errors.New("base and head are the same commit, so there is nothing to review. Use the commit before the change as base.")
	if j.base == j.head {
		// Identical strings need no git to know there is nothing to review.
		return "", same
	}
	var commits [2]string
	for i, rev := range []string{j.base, j.head} {
		var err error
		if commits[i], err = git("rev-parse", "--verify", "--quiet", rev+"^{commit}"); err != nil {
			if ctx.Err() != nil {
				return "", failed
			}
			return "stated only", nil
		}
	}
	if commits[0] == commits[1] {
		// Different strings can still resolve to one commit, such as an abbreviated SHA.
		return "", same
	}
	if _, err := git("merge-base", "--is-ancestor", j.base, j.head); err != nil {
		var exitErr *exec.ExitError
		if ctx.Err() == nil && errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", errors.New("Use a base that is an ancestor of head.")
		}
		return "", failed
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
			if ok && strings.HasSuffix(strings.ToLower(strings.TrimSpace(line)), "<"+strings.ToLower(address)) {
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
		case path == ".githooks/readme.md", path == ".github/readme.md":
			// Other Markdown here can be hook inputs or forge templates.
			continue
		// The shared hook README still follows the .agents/ rule (ADR 0020).
		case strings.HasPrefix(path, ".agents/hooks/") && path != ".agents/hooks/readme.md", strings.HasPrefix(path, ".githooks/"),
			criticalQuotaPath(path), path == "tools/check.py", path == "tools/copy_shared.py",
			path == "tools/install_betterleaks.py", path == "tools/betterleaks.json",
			path == ".claude/settings.json", path == ".codex/hooks.json", path == ".agents/hooks.json",
			path == ".vibe/hooks.toml", path == ".grok/hooks/quota-start.json", path == ".cursor/hooks.json",
			path == ".agents/skills/wizard/template.sh":
			j.risk = "critical"
			return source
		case name == "agents.md", name == "claude.md", name == "gemini.md", strings.HasPrefix(path, ".agents/"),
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

func criticalQuotaPath(path string) bool {
	if !strings.HasPrefix(path, "tools/t3-quota-mcp/") {
		return false
	}
	// Markdown and text fixtures are policy inputs. Other docs still pass
	// through the agent-rule checks above, including nested AGENTS.md files.
	return strings.Contains(path, "/testdata/") ||
		(!strings.HasSuffix(path, ".md") && !strings.HasSuffix(path, ".txt"))
}
