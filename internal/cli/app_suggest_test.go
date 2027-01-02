// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/config"
)

// onItsOwn returns a machine whose home folder is a new one. The target cannot be in the home
// folder, and on Windows the folders of a test are in that of the person.
func onItsOwn(t *testing.T) *machine {
	m := newMachine(t)
	if err := m.dir.SetHome(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return m
}

// asOn lets the machine be another system for the suggestions.
func asOn(t *testing.T, system string) {
	was := systemName
	systemName = system
	t.Cleanup(func() { systemName = was })
}

// withHome gives the machine a configuration for the whole home folder, with the suggested
// excludes but for some.
func (m *machine) withHome(without ...string) {
	m.t.Helper()
	text := string(newConfig(systemName, "", "\ntarget: "+quotedYAML(m.t.TempDir()), "  - path: '~'"))
	for _, rule := range without {
		line := "  - '" + rule + "'\n"
		if !strings.Contains(text, line) {
			m.t.Fatalf("%s is not suggested", rule)
		}
		text = strings.Replace(text, line, "", 1)
	}
	m.configure(text)
}

func (m *machine) suggestions(a *App) (rules []string) {
	m.t.Helper()
	groups, err := a.Suggestions(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	for _, g := range groups {
		if g.About == "" || len(g.Rules) == 0 {
			m.t.Errorf("%+v", g)
		}
		rules = append(rules, g.Rules...)
	}
	return rules
}

func (m *machine) wantSuggestions(a *App, want ...string) {
	m.t.Helper()
	if got := m.suggestions(a); !slices.Equal(got, want) {
		m.t.Errorf("suggested %q, want %q", got, want)
	}
}

const docker = "~/Library/Containers/com.docker.docker/Data/vms"

func TestSuggestions(t *testing.T) {
	asOn(t, "darwin")
	m := onItsOwn(t)
	m.withHome("GPUCache", "~/.cache", docker)
	a := m.app()
	m.wantSuggestions(a, "GPUCache", "~/.cache", docker)
	groups, err := a.Suggestions(t.Context())
	if err != nil || groups[0].Data || !groups[len(groups)-1].Data {
		t.Errorf("%+v, %v", groups, err)
	}
	m.wantSuggestions(a, "GPUCache", "~/.cache", docker) // as there was no answer

	before := m.text()
	if err := a.SaveSuggestions(t.Context(), []string{"GPUCache"}, []string{"GPUCache", docker}); err != nil {
		t.Fatal(err)
	}
	if after := m.text(); !strings.Contains(after, "GPUCache") || strings.Contains(after, docker) || len(after) > len(before)+40 {
		t.Error(after)
	}
	m.wantSuggestions(a, "~/.cache") // which was not shown
	before = m.text()
	if err := a.SaveSuggestions(t.Context(), nil, []string{"~/.cache"}); err != nil {
		t.Fatal(err)
	}
	if m.text() != before {
		t.Error("a no has changed the configuration")
	}
	m.wantSuggestions(a)

	wantError(t, a.SaveSuggestions(t.Context(), []string{"~/Documents"}, nil), "bad-rule")
	wantError(t, a.SaveSuggestions(t.Context(), nil, []string{"~/Documents"}), "bad-rule")
}

// What the person removes was on the list, and so it is not suggested to them.
func TestRemovedRulesAreNotSuggested(t *testing.T) {
	asOn(t, "darwin")
	m := onItsOwn(t)
	m.withHome()
	a := m.app()
	m.wantSuggestions(a)
	m.withHome("node_modules", docker)
	m.wantSuggestions(a)
	// A file that is damaged costs one more question, and no more.
	if err := os.WriteFile(m.dir.Offered(), []byte("[\"node_"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.wantSuggestions(a, "node_modules", docker)
	if err := a.SaveSuggestions(t.Context(), nil, []string{"node_modules", docker}); err != nil {
		t.Fatal(err)
	}
	m.wantSuggestions(a)
}

func TestSuggestionsFitTheFolders(t *testing.T) {
	asOn(t, "darwin")
	m := onItsOwn(t)
	set := func(folders, exclude string) {
		t.Helper()
		m.configure("target: " + quotedYAML(t.TempDir()) + "\nfolders:\n" + folders + "exclude: " + exclude + "\n")
	}
	// Only names without a place can be in Documents.
	set("  - path: ~/Documents\n", "[GPUCache]")
	got := m.suggestions(m.app())
	if !slices.Contains(got, "node_modules") || slices.Contains(got, "GPUCache") || slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, "~/") }) {
		t.Errorf("for Documents: %q", got)
	}
	// What is left out with more around it already says nothing new, and what would leave out a
	// whole folder is no good.
	set("  - path: '~'\n  - path: ~/.cache/models\n", "[~/Library]")
	got = m.suggestions(m.app())
	if !slices.Contains(got, "~/.cargo/registry") || slices.Contains(got, "~/.cache") || slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, "~/Library/") }) {
		t.Errorf("for all but Library: %q", got)
	}
	// A rule for the only folder that it is about is enough.
	set("  - path: ~/Documents\n    exclude: [node_modules]\n", "[]")
	if got := m.suggestions(m.app()); slices.Contains(got, "node_modules") {
		t.Errorf("for a rule in the folder: %q", got)
	}
}

func TestSuggestionsWithoutASetup(t *testing.T) {
	m := onItsOwn(t)
	if err := os.Remove(m.dir.Config()); err != nil {
		t.Fatal(err)
	}
	_, err := m.app().Suggestions(t.Context())
	wantError(t, err, "not-set-up")
}

// Every suggestion can be added to a configuration that has none, on each system.
func TestAllSuggestionsCanBeAdded(t *testing.T) {
	for _, system := range []string{"darwin", "linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			asOn(t, system)
			m := onItsOwn(t)
			m.configure("target: " + quotedYAML(t.TempDir()) + "\nfolders:\n  - path: '~'\n")
			a := m.app()
			all := m.suggestions(a)
			if !slices.Equal(all, suggestedRules()) {
				t.Errorf("suggested %q", all)
			}
			if err := a.SaveSuggestions(t.Context(), all, all); err != nil {
				t.Fatal(err)
			}
			written, err := config.ReadWritten([]byte(m.text()))
			if err != nil || !slices.Equal(written.Exclude, all) {
				t.Errorf("%q, %v", written.Exclude, err)
			}
			m.wantSuggestions(a)
		})
	}
}

// The example is written for the person to change, so what they remove before the window sees it
// counts too.
func TestSetupKeepsWhatItSuggests(t *testing.T) {
	m := onItsOwn(t)
	if err := os.Remove(m.dir.Config()); err != nil {
		t.Fatal(err)
	}
	m.run(t.Context(), "setup")
	m.configure("target: " + quotedYAML(t.TempDir()) + "\nfolders:\n  - path: '~'\n")
	m.wantSuggestions(m.app())
}
