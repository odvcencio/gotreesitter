package grammarpatch

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const npmCIMaxAttempts = 4

var (
	npmCIRetryBaseDelay = 2 * time.Second
	npmCIRetrySleep     = time.Sleep
	pinnedGeneratorRoot = "/opt/tree-sitter-cli"
	transientHTTPCodeRe = regexp.MustCompile(`(?i)\b(?:status(?:\s+code)?|http(?:\s+status)?|response\s+code)[:\s]+(?:408|429|[56]\d\d)\b|\b(?:e408|e429|e[56]\d\d)\b`)
)

func isTransientNPMCIError(output string) bool {
	if transientHTTPCodeRe.MatchString(output) {
		return true
	}
	lower := strings.ToLower(output)
	for _, needle := range []string{
		"download failed",
		"econnreset",
		"etimedout",
		"eai_again",
		"enotfound",
		"epipe",
		"econnrefused",
		"ehostunreach",
		"enetunreach",
		"socket hang up",
		"fetch failed",
		"network timeout",
		"premature close",
		"unexpected end of file",
		"unexpected eof",
		"eintegrity",
		"z_buf_error",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func runNPMCIWithRetry(repoDir string, extraArgs ...string) error {
	args := append([]string{"ci"}, extraArgs...)
	delay := npmCIRetryBaseDelay
	for attempt := 1; attempt <= npmCIMaxAttempts; attempt++ {
		install := exec.Command("npm", args...)
		install.Dir = repoDir
		out, err := install.CombinedOutput()
		if err == nil {
			return nil
		}
		trimmed := strings.TrimSpace(string(out))
		if attempt == npmCIMaxAttempts || !isTransientNPMCIError(trimmed) {
			if attempt > 1 {
				return fmt.Errorf("npm ci (after %d attempts): %v: %s", attempt, err, trimmed)
			}
			return fmt.Errorf("npm ci: %v: %s", err, trimmed)
		}
		npmCIRetrySleep(delay)
		delay *= 2
	}
	return nil
}

func resolvePinnedGenerator(version string) string {
	if pinnedGeneratorRoot != "" {
		candidate := filepath.Join(pinnedGeneratorRoot, version, "bin", "tree-sitter")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "tree-sitter"
}

// Regenerate rebuilds parser.c after an overlay using its pinned generator.
// Grammars with an npm lockfile retain their own installer; grammars with
// GeneratorVersion use a pinned CLI from /opt/tree-sitter-cli/<version> or PATH.
func Regenerate(repoDir, subdir string, spec Spec) error {
	generator := filepath.Join(repoDir, "node_modules", ".bin", "tree-sitter")
	if spec.GeneratorVersion == "" {
		// npm lifecycle scripts install the CLI executable; keep them enabled.
		if err := runNPMCIWithRetry(repoDir); err != nil {
			return err
		}
	} else {
		if spec.InstallDependencies {
			if err := runNPMCIWithRetry(repoDir, "--ignore-scripts"); err != nil {
				return err
			}
		}
		generator = resolvePinnedGenerator(spec.GeneratorVersion)
		out, err := exec.Command(generator, "--version").CombinedOutput()
		if err != nil {
			return fmt.Errorf("tree-sitter %s required to regenerate patched grammar: %w: %s", spec.GeneratorVersion, err, strings.TrimSpace(string(out)))
		}
		fields := strings.Fields(string(out))
		if len(fields) < 2 || fields[0] != "tree-sitter" || fields[1] != spec.GeneratorVersion {
			return fmt.Errorf("tree-sitter %s required to regenerate patched grammar; found %q", spec.GeneratorVersion, strings.TrimSpace(string(out)))
		}
	}
	var generate *exec.Cmd
	if spec.GenerateFromJSON {
		srcDir := filepath.Join(repoDir, subdir)
		generate = exec.Command(generator, "generate", "--abi", "15", "-o", srcDir, filepath.Join(srcDir, "grammar.json"))
	} else {
		generate = exec.Command(generator, "generate")
	}
	generate.Dir = filepath.Join(repoDir, filepath.Dir(subdir))
	if out, err := generate.CombinedOutput(); err != nil {
		return fmt.Errorf("tree-sitter generate: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
