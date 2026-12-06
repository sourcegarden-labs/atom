package guard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Builtins ship inside the binary. Each one checks exactly one thing.
var Builtins = map[string]func(Env) Result{
	"files-unchanged": filesUnchanged,
	"no-pii":          noPII,
	"sources-exist":   sourcesExist,
	"run":             runCommand,
}

// files-unchanged <path>...: frozen files must be byte-identical to the baseline.
func filesUnchanged(env Env) Result {
	if len(env.Args) == 0 {
		return fail("files-unchanged needs at least one path")
	}
	var changed []string
	for _, p := range env.Args {
		want, err := hashFile(filepath.Join(env.Baseline, p))
		if err != nil {
			return fail("frozen file %s is not in the baseline", p)
		}
		got, err := hashFile(filepath.Join(env.Dir, p))
		if err != nil || got != want {
			changed = append(changed, p)
		}
	}
	if len(changed) > 0 {
		return fail("frozen files changed or missing: %s", strings.Join(changed, ", "))
	}
	return pass()
}

var (
	reEmail = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	rePhone = regexp.MustCompile(`(?:\+|\b00)\d{2}[\d /-]{7,}\d`)
	reIBAN  = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){3,7}\b`)
)

// no-pii [skip-dir...]: no e-mail addresses, phone numbers or IBANs in text files.
// The reason gives counts and files, never the values.
func noPII(env Env) Result {
	skip := map[string]bool{}
	for _, a := range env.Args {
		skip[strings.TrimSuffix(a, "/")] = true
	}
	var hits []string
	filepath.WalkDir(env.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(env.Dir, p)
		if d.IsDir() {
			if skip[rel] {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !d.Type().IsRegular() || info.Size() > 2<<20 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(b, 0) >= 0 {
			return nil
		}
		var parts []string
		for name, re := range map[string]*regexp.Regexp{"e-mail": reEmail, "phone": rePhone, "iban": reIBAN} {
			if n := len(re.FindAll(b, -1)); n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", n, name))
			}
		}
		if len(parts) > 0 {
			sort.Strings(parts)
			hits = append(hits, rel+" ("+strings.Join(parts, ", ")+")")
		}
		return nil
	})
	if len(hits) > 0 {
		sort.Strings(hits)
		return fail("possible personal data: %s", strings.Join(hits, "; "))
	}
	return pass()
}

var reLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)

// sources-exist: every relative link in a markdown file must point to a file in the submission.
func sourcesExist(env Env) Result {
	var missing []string
	filepath.WalkDir(env.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(env.Dir, p)
		for _, m := range reLink.FindAllSubmatch(b, -1) {
			link := string(m[1])
			if strings.Contains(link, "://") || strings.HasPrefix(link, "mailto:") || strings.HasPrefix(link, "#") {
				continue
			}
			link, _, _ = strings.Cut(link, "#")
			target := filepath.Clean(filepath.Join(filepath.Dir(p), link))
			inside, _ := filepath.Rel(env.Dir, target)
			if strings.HasPrefix(inside, "..") {
				missing = append(missing, rel+" -> "+link+" (outside submission)")
				continue
			}
			if _, err := os.Stat(target); err != nil {
				missing = append(missing, rel+" -> "+link)
			}
		}
		return nil
	})
	if len(missing) > 0 {
		return fail("missing sources: %s", strings.Join(missing, "; "))
	}
	return pass()
}

// run <cmd> [args...]: passes if the command exits 0. Output is not passed on, only the exit code.
func runCommand(env Env) Result {
	if len(env.Args) == 0 {
		return fail("run needs a command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, env.Args[0], env.Args[1:]...)
	cmd.Dir = env.Dir
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fail("%s timed out", env.Args[0])
		}
		return fail("%s failed (%v)", env.Args[0], err)
	}
	return pass()
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
