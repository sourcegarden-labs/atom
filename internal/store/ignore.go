package store

import (
	"bufio"
	"os"
	"path"
	"regexp"
	"strings"
)

// Always ignored: atom's own task files and version-control metadata.
var alwaysIgnored = map[string]bool{".atom": true, ".git": true}

// rule is one .gitignore line. atom reads .gitignore files itself; git is not needed.
type rule struct {
	base    string // directory of the .gitignore, relative to the root ("" = root)
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
}

type ignorer struct{ rules []rule }

// load adds the rules of dir/.gitignore (dir relative to root, "/"-separated).
func (ig *ignorer) load(root, dir string) {
	f, err := os.Open(path.Join(root, dir, ".gitignore"))
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " \t\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := rule{base: dir}
		if strings.HasPrefix(line, "!") {
			r.negate, line = true, line[1:]
		}
		line = strings.TrimPrefix(line, `\`)
		if strings.HasSuffix(line, "/") {
			r.dirOnly, line = true, strings.TrimSuffix(line, "/")
		}
		anchored := strings.Contains(line, "/")
		line = strings.TrimPrefix(line, "/")
		expr := globToRegexp(line)
		if anchored {
			r.re = regexp.MustCompile("^" + expr + "$")
		} else {
			r.re = regexp.MustCompile("(^|/)" + expr + "$")
		}
		ig.rules = append(ig.rules, r)
	}
}

// ignored reports whether rel ("/"-separated, relative to root) is ignored. Last match wins.
func (ig *ignorer) ignored(rel string, isDir bool) bool {
	if alwaysIgnored[path.Base(rel)] {
		return true
	}
	out := false
	for _, r := range ig.rules {
		p := rel
		if r.base != "" {
			if !strings.HasPrefix(rel, r.base+"/") {
				continue
			}
			p = strings.TrimPrefix(rel, r.base+"/")
		}
		if r.dirOnly && !isDir {
			continue
		}
		if r.re.MatchString(p) {
			out = !r.negate
		}
	}
	return out
}

func globToRegexp(g string) string {
	var b strings.Builder
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch {
		case c == '*' && i+1 < len(g) && g[i+1] == '*':
			i++
			if i+1 < len(g) && g[i+1] == '/' {
				i++
				b.WriteString("(.*/)?") // "**/" = any number of directories
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			j := strings.IndexByte(g[i:], ']')
			if j < 0 {
				b.WriteString(`\[`)
				continue
			}
			class := g[i+1 : i+j]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + class + "]")
			i += j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}
