// Command licenses writes one file with the license of this server and of
// everything built into it: every Go module, the C code inside those, and Go
// itself. The Docker image holds it; LCS for the Mac has the same list under
// Licenses (macos/scripts/bundled-licenses.sh in the app's repo).
//
//	go run ./cmd/licenses [-commit <hash>] <out file>
//
// It fails when a module has no license file, or one that isn't UTF-8.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const repo = "https://github.com/rthaines211/local-comic-server"

func main() {
	log.SetFlags(0)
	commit := flag.String("commit", "", "the commit this is built from")
	flag.Parse()
	if flag.NArg() != 1 {
		log.Fatal("usage: licenses [-commit <hash>] <out file>")
	}
	text, err := collect(".", *commit)
	if err == nil {
		err = os.WriteFile(flag.Arg(0), text, 0o644)
	}
	if err != nil {
		log.Fatal("licenses: ", err)
	}
}

// collect gathers the licenses for the server in dir. Each starts with a line
// "=== <name>".
func collect(dir, commit string) ([]byte, error) {
	var out bytes.Buffer
	add := func(name, file, before string) error {
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if !utf8.Valid(b) {
			return fmt.Errorf("%s isn't UTF-8", file)
		}
		fmt.Fprintf(&out, "=== %s\n%s%s\n\n", name, before, bytes.TrimRight(b, "\n"))
		return nil
	}

	source := repo
	if commit != "" {
		source += "/tree/" + commit
	}
	if err := add("LCS server", filepath.Join(dir, "LICENSE"), "Source code of this version:\n\n"+source+"\n\n"); err != nil {
		return nil, err
	}
	// Code the server embeds that is no Go module.
	embedded, err := filepath.Glob(filepath.Join(dir, "LICENSE-*.txt"))
	if err != nil {
		return nil, err
	}
	for _, f := range embedded {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "LICENSE-"), ".txt")
		if err := add("LCS server ("+name+")", f, ""); err != nil {
			return nil, err
		}
	}

	mods, err := modules(dir)
	if err != nil {
		return nil, err
	}
	for _, m := range mods {
		files, err := licenseFiles(m.dir)
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			return nil, fmt.Errorf("no license file for %s", m.path)
		}
		for _, f := range files {
			name := m.path
			if sub, _ := filepath.Rel(m.dir, filepath.Dir(f)); sub != "." {
				name += " (" + filepath.ToSlash(sub) + ")"
			}
			if err := add(name, f, ""); err != nil {
				return nil, err
			}
		}
	}

	goroot, err := goOutput(dir, "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	goLicense := filepath.Join(strings.TrimSpace(goroot), "LICENSE")
	if _, err := os.Stat(goLicense); err != nil { // Homebrew has it one up
		goLicense = filepath.Join(strings.TrimSpace(goroot), "..", "LICENSE")
	}
	if err := add("Go", goLicense, ""); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type module struct{ path, dir string }

// modules are the ones whose code is in the server built from dir.
func modules(dir string) ([]module, error) {
	list, err := goOutput(dir, "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Dir}}{{end}}{{end}}", ".")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(list), "\n")
	slices.Sort(lines)
	var out []module
	for _, line := range slices.Compact(lines) {
		if path, dir, ok := strings.Cut(line, "\t"); ok {
			out = append(out, module{path, dir})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("go list named no modules")
	}
	return out, nil
}

var licenseName = regexp.MustCompile(`(?i)^(LICEN[SC]E|COPYING|NOTICE)`)

func licenseFiles(dir string) (files []string, err error) {
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && licenseName.MatchString(e.Name()) {
			files = append(files, path)
		}
		return err
	})
	return files, err
}

func goOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	return string(out), err
}
