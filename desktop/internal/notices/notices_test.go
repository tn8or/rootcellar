// SPDX-License-Identifier: MPL-2.0

package notices

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write THIRD-PARTY-NOTICES.txt")

const head = `Rootcellar is under the Mozilla Public License 2.0, which is at https://mozilla.org/MPL/2.0/.
Its source is at https://github.com/tn8or/rootcellar.

It has parts that others made. These are they, with their licences, for the window and
the command on all systems. Not all parts are in each program. Some files only
name their makers. The licence of those is under the name of the project they are from.

restic, which makes the backups, is not in here. Rootcellar gets it from its makers:
https://github.com/restic/restic, under the BSD 2-Clause License.
`

// programs are all that is given to people: the folder of the module, the package, the systems.
var programs = []struct{ dir, pkg, systems string }{
	{"../..", ".", "windows/amd64 darwin/amd64 darwin/arm64"},
	{"../../..", "./cmd/rootcellar", "windows/amd64 darwin/amd64 darwin/arm64 linux/amd64 linux/arm64"},
}

// madeFrom names the source of files that are in a package without their notices.
var madeFrom = map[string]string{
	"github.com/wailsapp/wails/v3/internal/assetserver/bundledassets": "internal/runtime/desktop/@wailsio/runtime/src",
}

// named are those whom a file in Wails names without the text of their licence. It is in the
// folder licences, as it was in the project that the file is from.
var named = map[string]struct{ from, licence string }{
	"the w32 authors":      {"github.com/AllenDang/w32", "w32.txt"},
	"the winc authors":     {"github.com/tadvi/winc", "winc.txt"},
	"tad vizbaras":         {"github.com/tadvi/winc", "winc.txt"}, // the only one of the Winc authors
	"ato araki":            {"github.com/atotto/clipboard", "clipboard.txt"},
	"the chromium authors": {}, // the file is only inspired by Chromium, and links to its licence
}

// kinds are the licences that may be in Rootcellar, by words that each has after plain.
var kinds = []struct{ name, words string }{
	{"MIT", "permission is hereby granted, free of charge, to any person obtaining a copy"},
	{"BSD", "redistribution and use in source and binary forms, with or without modification, are permitted"},
	{"ISC", "permission to use, copy, modify, and or distribute this software for any purpose"},
	{"ISC", "permission to use, copy, modify, and distribute this software for any purpose"},
	{"Apache-2.0", "apache license version 2.0"},
	{"Apache-2.0", "licensed under the apache license, version 2.0"},
}

type module struct{ Path, Version, Dir string }

type pkg struct {
	ImportPath, Dir string
	Standard        bool
	Module          *module

	GoFiles, CgoFiles, CFiles, CXXFiles, MFiles, HFiles, SFiles, SysoFiles, EmbedFiles []string
}

// linked returns the packages of a program.
func linked(t *testing.T, dir, name, system string) []pkg {
	t.Helper()
	goos, arch, _ := strings.Cut(system, "/")
	cgo := "0"
	if goos == "darwin" {
		cgo = "1"
	}
	cmd := exec.Command("go", "list", "-deps", "-json", "-tags", "production", name)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED="+cgo)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s for %s: %v", name, system, err)
	}
	var all []pkg
	for d := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p pkg
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			return all
		} else if err != nil {
			t.Fatal(err)
		}
		all = append(all, p)
	}
}

func read(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

var licenceFile = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice)(\.(txt|md))?$`)

// texts are the licence files of a folder and those above it, up to the module.
func texts(t *testing.T, mod module, dir string) (files []string) {
	t.Helper()
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if licenceFile.MatchString(e.Name()) && !e.IsDir() {
				files = append(files, filepath.Join(dir, e.Name()))
			}
		}
		if dir == mod.Dir || len(dir) < len(mod.Dir) {
			return files
		}
		dir = filepath.Dir(dir)
	}
}

// plain is a text without what depends on how it is written in a file.
func plain(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return strings.ContainsRune(" \t\n*/#", r) })
	return strings.Join(words, " ")
}

func kindOf(text string) string {
	for _, k := range kinds {
		if strings.Contains(plain(text), k.words) {
			return k.name
		}
	}
	return ""
}

var (
	holder = regexp.MustCompile(`(?i)copyright\s+(?:(?:\(c\)|©)\s*)?\d{4}(?:\s*[-,]\s*(?:\d{4}|present))*,?\s+([^<(\n]+)`)
	rights = regexp.MustCompile(`(?i)[.,]?\s*all rights reserved.*|[\s.,*/)]+$`)
	block  = regexp.MustCompile(`(?s)/\*.*?\*/|(?m:^[ \t]*//[^\n]*\n)+`)
)

func holders(text string) (all []string) {
	for _, m := range holder.FindAllStringSubmatch(text, -1) {
		all = append(all, strings.ToLower(rights.ReplaceAllString(m[1], "")))
	}
	return all
}

// unmarked removes the marks of a comment.
func unmarked(comment string) string {
	var lines []string
	for line := range strings.Lines(strings.TrimSpace(comment)) {
		line = strings.TrimSpace(line)
		for _, mark := range []string{"/*", "*/", "//", "*"} {
			line = strings.TrimPrefix(line, mark)
		}
		lines = append(lines, strings.TrimSpace(strings.TrimSuffix(line, "*/")))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// entry is one part of the file: a text, and what it is for.
type entry struct {
	text string
	of   []string
}

type notices struct {
	t    *testing.T
	all  []*entry
	kind map[string][]string // the licences of each module
}

func (n *notices) add(text, of string) {
	text = strings.TrimSpace(text)
	for _, e := range n.all {
		if plain(e.text) == plain(text) {
			if !slices.Contains(e.of, of) {
				e.of = append(e.of, of)
			}
			return
		}
	}
	n.all = append(n.all, &entry{text, []string{of}})
}

// source adds what a file says about others than those in the licences of its module.
func (n *notices) source(mod module, file, licences string) {
	content := read(n.t, file)
	rel, err := filepath.Rel(mod.Dir, file)
	if err != nil {
		n.t.Fatal(err)
	}
	name := path.Join(mod.Path, filepath.ToSlash(rel))
	known := append(holders(licences), "the go authors") // theirs is always there
	for _, comment := range block.FindAllString(content, -1) {
		for _, who := range holders(comment) {
			switch {
			case slices.Contains(known, who):
			case kindOf(comment) != "":
				n.add(unmarked(comment), name)
			default:
				origin, ok := named[who]
				if !ok {
					n.t.Errorf("%s names %q, and there is no licence of them: look it up, put it in licences, and add it to named", name, who)
					continue
				}
				n.add(unmarked(comment), name)
				if origin.licence == "" {
					continue
				}
				text := read(n.t, filepath.Join("licences", origin.licence))
				if kindOf(text) == "" {
					n.t.Errorf("licences/%s is not a licence that is known here", origin.licence)
				}
				n.add(text, origin.from)
			}
		}
	}
}

func (n *notices) pkg(p pkg) {
	if p.Standard {
		return
	}
	mod := *p.Module
	if strings.HasPrefix(mod.Path, "github.com/tn8or/rootcellar") {
		return
	}
	files := texts(n.t, mod, p.Dir)
	all := ""
	for _, file := range files {
		text := read(n.t, file)
		if kind := kindOf(text); kind != "" {
			if !slices.Contains(n.kind[mod.Path], kind) {
				n.kind[mod.Path] = append(n.kind[mod.Path], kind)
			}
		} else if !strings.HasPrefix(strings.ToUpper(filepath.Base(file)), "NOTICE") {
			n.t.Errorf("%s has a licence that is not known here", file)
		}
		of := mod.Path
		if dir := filepath.Dir(file); dir != mod.Dir {
			rel, _ := filepath.Rel(mod.Dir, dir)
			of = path.Join(of, filepath.ToSlash(rel))
		}
		n.add(text, of)
		all += text + "\n"
	}
	if all == "" {
		n.t.Errorf("%s has no licence", p.ImportPath)
	}
	for _, list := range [][]string{p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.SFiles} {
		for _, file := range list {
			n.source(mod, filepath.Join(p.Dir, file), all)
		}
	}
	for _, file := range p.SysoFiles {
		n.t.Errorf("%s has %s, which is a program without its source: look up its licence", p.ImportPath, file)
	}
	if from := madeFrom[p.ImportPath]; from != "" {
		made := filepath.Join(mod.Dir, filepath.FromSlash(from))
		err := filepath.WalkDir(made, func(file string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() && !strings.Contains(e.Name(), ".test.") {
				n.source(mod, file, all)
			}
			return err
		})
		if err != nil {
			n.t.Error(err)
		}
	}
}

func collect(t *testing.T) string {
	n := &notices{t: t, kind: map[string][]string{}}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	n.add(read(t, filepath.Join(strings.TrimSpace(string(goroot)), "LICENSE")), "The Go programming language")
	seen := map[string]bool{}
	for _, program := range programs {
		for system := range strings.FieldsSeq(program.systems) {
			for _, p := range linked(t, program.dir, program.pkg, system) {
				// Another system can have other files of the same package.
				if key := fmt.Sprint(p.ImportPath, p.GoFiles, p.CgoFiles, p.SFiles); !seen[key] {
					seen[key] = true
					n.pkg(p)
				}
			}
		}
	}
	for _, e := range n.all {
		slices.Sort(e.of)
	}
	slices.SortFunc(n.all, func(a, b *entry) int { return cmp.Or(cmp.Compare(a.of[0], b.of[0]), cmp.Compare(a.text, b.text)) })
	var b strings.Builder
	b.WriteString(head)
	for _, e := range n.all {
		fmt.Fprintf(&b, "\n%s\n%s\n%s\n\n%s\n", strings.Repeat("-", 80), strings.Join(e.of, "\n"), strings.Repeat("-", 80), e.text)
	}
	return b.String()
}

func TestNotices(t *testing.T) {
	want := collect(t)
	if t.Failed() {
		return
	}
	if *update {
		if err := os.WriteFile("THIRD-PARTY-NOTICES.txt", []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if strings.ReplaceAll(Text, "\r\n", "\n") != want {
		t.Errorf("THIRD-PARTY-NOTICES.txt is out of date: run \"go test ./internal/notices -update\" in desktop (here on %s)", runtime.GOOS)
	}
}
