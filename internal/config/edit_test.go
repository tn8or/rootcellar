// SPDX-License-Identifier: MPL-2.0

package config

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const target = "target: sftp://u12345@example.com/backup\n"

func on(b bool) *bool { return &b }

// Each case is the text before and after, without the target.
func TestEdit(t *testing.T) {
	every := func(path, every string) Change { return Change{Every: map[string]string{path: every}} }
	add := func(rules ...string) Change { return Change{Exclude: Rules{Add: rules}} }
	remove := func(rules ...string) Change { return Change{Exclude: Rules{Remove: rules}} }
	in := func(path string, r Rules) Change { return Change{ExcludeIn: map[string]Rules{path: r}} }
	keep := func(days, months int) Change { return Change{Retention: &RetentionChange{days, months}} }
	mail := func(to, from, host string, port int, user string) Change {
		return Change{Mail: &MailChange{Enabled: true, To: to, From: from, Host: host, Port: port, User: user, Password: "secret"}}
	}
	photosTo := func(on bool, portion, keepFree int) Change {
		return Change{Photos: &PhotosChange{on, portion, keepFree}}
	}
	for name, tc := range map[string]struct {
		before string
		change Change
		after  string // "" if it must be refused
	}{
		"nothing": {"folders: [{path: /a}] # x\n", Change{}, "folders: [{path: /a}] # x\n"},

		"every": {"folders:\n  - path: ~/a # mine\n    every:   4h  # often\n", every("~/a", "24h"),
			"folders:\n  - path: ~/a # mine\n    every:   24h  # often\n"},
		"every, in quotes":    {"folders:\n- path: /a\n  every: \"4h\"\n", every("/a", "1h"), "folders:\n- path: /a\n  every: \"1h\"\n"},
		"every, in others":    {"folders:\n- path: /a\n  every: '4h'\n", every("/a", "1h"), "folders:\n- path: /a\n  every: '1h'\n"},
		"every, not there":    {"folders:\n  - path: /a # x\n\n  - path: /b\n", every("/a", "1h"), "folders:\n  - path: /a # x\n    every: 1h\n\n  - path: /b\n"},
		"every, empty":        {"folders:\n  - path: /a\n    every: # x\n", every("/a", "1h"), "folders:\n  - path: /a\n    every: 1h # x\n"},
		"every, in one line":  {"folders: [{path: /a}, {path: /b}]\n", every("/a", "1h"), "folders: [{path: /a, every: 1h}, {path: /b}]\n"},
		"every, in braces":    {"folders:\n  - { every: 4h, path: /a }\n", every("/a", "1h"), "folders:\n  - { every: 1h, path: /a }\n"},
		"every, by an anchor": {"folders:\n  - path: /a\n    every: &e 4h\n  - {path: /b, every: *e}\n", every("/a", "1h"), ""},
		"every, by an alias":  {"folders:\n  - path: /a\n    every: &e 4h\n  - {path: /b, every: *e}\n", every("/b", "1h"), ""},
		"every, home folder":  {"folders:\n  - path: ~\n", every("~", "1h"), "folders:\n  - path: ~\n    every: 1h\n"},
		"every, no line end":  {"folders:\n  - path: /a", every("/a", "1h"), "folders:\n  - path: /a\n    every: 1h"},
		"every, Windows":      {"folders:\r\n  - path: /a\r\n", every("/a", "1h"), "folders:\r\n  - path: /a\r\n    every: 1h\r\n"},
		"every, below":        {"folders:\n  -\n    # x\n    path: /a\n", every("/a", "1h"), "folders:\n  -\n    # x\n    path: /a\n    every: 1h\n"},
		"every, other letters": {"folders: [{path: '/é👩‍👧', every: 4h}]\n", every("/é👩‍👧", "1h"),
			"folders: [{path: '/é👩‍👧', every: 1h}]\n"},

		"rule": {"exclude:\n  # Caches\n  - a\n\n  # Mine\n  - 'b' # c\n\n# folders\nfolders: [{path: /a}]\n", add("*.iso"),
			"exclude:\n  # Caches\n  - a\n\n  # Mine\n  - 'b' # c\n  # Added in the app.\n  - '*.iso'\n\n# folders\nfolders: [{path: /a}]\n"},
		"rules, twice": {"exclude:\n  # Caches\n  - a\nfolders: [{path: /a}]\n", add("b", "c", "b"),
			"exclude:\n  # Caches\n  - a\n  # Added in the app.\n  - 'b'\n  - 'c'\nfolders: [{path: /a}]\n"},
		"rule, no comments": {"exclude:\n- a\nfolders: [{path: /a}]\n", add("it's"), "exclude:\n- a\n- 'it''s'\nfolders: [{path: /a}]\n"},
		"rule, in a row": {"exclude: [a, \"b,]\", 'c''d' ]  # e\nfolders: [{path: /a}]\n", add("[x]"),
			"exclude: [a, \"b,]\", 'c''d', '[x]' ]  # e\nfolders: [{path: /a}]\n"},
		"rule, in rows": {"exclude: [\n  a, # [1]\n  b, # 2\n]\nfolders: [{path: /a}]\n", add("c"),
			"exclude: [\n  a, # [1]\n  b, 'c', # 2\n]\nfolders: [{path: /a}]\n"},
		"rule, empty list":     {"exclude: []\nfolders: [{path: /a}]\n", add("a"), "exclude: ['a']\nfolders: [{path: /a}]\n"},
		"rule, no list":        {"exclude: # x\n  # - a\nfolders: [{path: /a}]\n", add("b"), "exclude: # x\n  - 'b'\n  # - a\nfolders: [{path: /a}]\n"},
		"rule, null":           {"exclude: null\nfolders: [{path: /a}]\n", add("b"), "exclude: ['b']\nfolders: [{path: /a}]\n"},
		"rule, no setting":     {"folders: [{path: /a}]", add("b"), "folders: [{path: /a}]\n\n# What to leave out in every folder.\nexclude:\n  - 'b'"},
		"rule, odd letters":    {"exclude: [a]\nfolders: [{path: /a}]\n", add("x\ny\"\\"), "exclude: [a, \"x\\U0000000Ay\\\"\\\\\"]\nfolders: [{path: /a}]\n"},
		"rule, there":          {"exclude: [a]\nfolders: [{path: /a}]\n", add("a"), "exclude: [a]\nfolders: [{path: /a}]\n"},
		"rule, shared list":    {"exclude: &x [a]\nfolders: [{path: /a, exclude: *x}]\n", add("b"), ""},
		"rule, shared lines":   {"exclude: &x\n  - a\nfolders: [{path: /a, exclude: *x}]\n", add("b"), ""},
		"rule, before the end": {"folders: [{path: /a}]\nexclude:\n  - a\n...\n", add("b"), "folders: [{path: /a}]\nexclude:\n  - a\n  - 'b'\n...\n"},

		"without a rule": {"exclude:\n  # Caches\n  - a\n  # Mine\n  - 'b' # c\n  - d\nfolders: [{path: /a}]\n", remove("b"),
			"exclude:\n  # Caches\n  - a\n  # Mine\n  - d\nfolders: [{path: /a}]\n"},
		"without the last":        {"exclude:\n  # Caches\n  - a\nfolders: [{path: /a}]\n", remove("a"), "exclude:\n  # Caches\nfolders: [{path: /a}]\n"},
		"without one of two":      {"exclude: [a, b, a]\nfolders: [{path: /a}]\n", remove("a"), "exclude: [b]\nfolders: [{path: /a}]\n"},
		"without one in a row":    {"exclude: [ a, b, c ]\nfolders: [{path: /a}]\n", remove("c"), "exclude: [ a, b ]\nfolders: [{path: /a}]\n"},
		"without all in a row":    {"exclude: [ a, b ]\nfolders: [{path: /a}]\n", remove("a", "b"), "exclude: [  ]\nfolders: [{path: /a}]\n"},
		"without one in rows":     {"exclude: [\n  a, # 1\n  b # 2\n]\nfolders: [{path: /a}]\n", remove("b"), "exclude: [\n  a, # 1\n]\nfolders: [{path: /a}]\n"},
		"without an anchor":       {"exclude:\n  - &x a\n  - *x\n  - b\nfolders: [{path: /a}]\n", remove("b"), "exclude:\n  - &x a\n  - *x\nfolders: [{path: /a}]\n"},
		"without what others use": {"exclude: [&x a, b]\nfolders: [{path: /a, exclude: [*x]}]\n", remove("a"), ""},
		"without one in lines": {"exclude:\n  - |-\n    a\n  - \"b\n    c\"\n  - d\nfolders: [{path: /a}]\n", remove("b c"),
			"exclude:\n  - |-\n    a\n  - d\nfolders: [{path: /a}]\n"},

		"without the last in the app": {"exclude:\n  # Caches\n  - a\n  # Added in the app.\n  - 'b'\nfolders: [{path: /a}]\n", remove("b"),
			"exclude:\n  # Caches\n  - a\nfolders: [{path: /a}]\n"},
		"without one of the app": {"exclude:\n  # Caches\n  - a\n  # Added in the app.\n  - 'b'\n  - 'c'\nfolders: [{path: /a}]\n", remove("b"),
			"exclude:\n  # Caches\n  - a\n  # Added in the app.\n  - 'c'\nfolders: [{path: /a}]\n"},
		"without the second of the app": {"exclude:\n  # Added in the app.\n  - 'b'\n  - 'c'\nfolders: [{path: /a}]\n", remove("c"),
			"exclude:\n  # Added in the app.\n  - 'b'\nfolders: [{path: /a}]\n"},
		"without the app's, before others": {"exclude:\n  # Added in the app.\n  - 'b'\n  # Mine\n  - c\nfolders: [{path: /a}]\n", remove("b"),
			"exclude:\n  # Mine\n  - c\nfolders: [{path: /a}]\n"},
		"without a rule, a comment further in": {"exclude:\n- a\n  # Photos I made\n- b\nfolders: [{path: /a}]\n", remove("a"),
			"exclude:\n  # Photos I made\n- b\nfolders: [{path: /a}]\n"},
		"rule, below a comment at the end": {"exclude:\n  # Caches\n  - a\n  # Photos\n\n# folders\nfolders: [{path: /a}]\n", add("b"),
			"exclude:\n  # Caches\n  - a\n  # Photos\n  # Added in the app.\n  - 'b'\n\n# folders\nfolders: [{path: /a}]\n"},
		"rule, below the heading at the end": {"exclude:\n  # Caches\n  - a\n  # Added in the app.\nfolders: [{path: /a}]\n", add("b"),
			"exclude:\n  # Caches\n  - a\n  # Added in the app.\n  - 'b'\nfolders: [{path: /a}]\n"},
		"rule, a comment that may be of what follows": {"exclude:\n# Caches\n- a\n# The folders\nfolders: [{path: /a}]\n", add("b"),
			"exclude:\n# Caches\n- a\n# Added in the app.\n- 'b'\n# The folders\nfolders: [{path: /a}]\n"},

		"rule in a folder": {"folders:\n  - path: /a\n    every: 4h\n    # exclude: [x]\n  - path: /b\n", in("/a", Rules{Add: []string{"b"}}),
			"folders:\n  - path: /a\n    every: 4h\n    exclude:\n      - 'b'\n    # exclude: [x]\n  - path: /b\n"},
		"rule in a folder, in braces": {"folders: [{path: /a}]\n", in("/a", Rules{Add: []string{"b"}}), "folders: [{path: /a, exclude: ['b']}]\n"},
		"rule in a folder, more": {"folders:\n  - path: /a\n    exclude: [\"*.x\"] # only here\n", in("/a", Rules{Add: []string{"b"}, Remove: []string{"*.x"}}),
			"folders:\n  - path: /a\n    exclude: ['b'] # only here\n"},

		"folder": {"# all\nfolders:\n  - path: ~/a\n    every: 4h\n    # x\n\n# end\n", Change{Add: []NewFolder{{"~/My b", "24h", []string{"*.x"}}}},
			"# all\nfolders:\n  - path: ~/a\n    every: 4h\n    # x\n  - path: ~/My b\n    every: 24h\n    exclude:\n      - '*.x'\n\n# end\n"},
		"folder, other style": {"folders:\n-   path: ~/a\n", Change{Add: []NewFolder{{`C:\b: #1`, "1h", nil}}},
			"folders:\n-   path: ~/a\n-   path: 'C:\\b: #1'\n    every: 1h\n"},
		"folder, in a row":    {"folders: [{path: /a}]\n", Change{Add: []NewFolder{{"~", "1h", []string{"x"}}}}, "folders: [{path: /a}, {path: ~, every: 1h, exclude: ['x']}]\n"},
		"folder, all in one":  {"{folders: [{path: /a}], TARGET}", Change{Add: []NewFolder{{"/b", "", nil}}, CloudFiles: on(true)}, "{folders: [{path: /a}, {path: /b}], TARGET, cloud_files: true}"},
		"folder, no line end": {"folders:\r\n  - path: /a", Change{Add: []NewFolder{{"/b", "1h", nil}}}, "folders:\r\n  - path: /a\r\n  - path: /b\r\n    every: 1h"},

		"without a folder": {"folders:\n  # one\n  - path: /a\n    exclude:\n      - x\n    # every: 4h\n\n  # two\n  - path: /b\n", Change{Remove: []string{"/a"}},
			"folders:\n  # one\n\n  # two\n  - path: /b\n"},
		"without the last folder":   {"folders:\n  - path: /a\n  - path: /b\n    every: 4h\n# end\n", Change{Remove: []string{"/b"}}, "folders:\n  - path: /a\n# end\n"},
		"without a folder in a row": {"folders: [{path: /a, exclude: [x, y]}, {path: /b}]\n", Change{Remove: []string{"/a"}}, "folders: [{path: /b}]\n"},
		"another folder":            {"folders:\n  - path: /a\n", Change{Remove: []string{"/a"}, Add: []NewFolder{{"/b", "", nil}}}, "folders:\n  - path: /b\n"},

		"cloud":              {"cloud_files: false # x\nfolders: [{path: /a}]\n", Change{CloudFiles: on(true)}, "cloud_files: true # x\nfolders: [{path: /a}]\n"},
		"cloud, old words":   {"cloud_files: no\nfolders: [{path: /a}]\n", Change{CloudFiles: on(true)}, "cloud_files: true\nfolders: [{path: /a}]\n"},
		"cloud, the same":    {"folders: [{path: /a}]\n", Change{CloudFiles: on(false)}, "folders: [{path: /a}]\n"},
		"cloud, not there":   {"folders: [{path: /a}]\n", Change{CloudFiles: on(true)}, "folders: [{path: /a}]\n\n" + CloudFilesSetting(true)},
		"battery":            {"on_battery: true # x\nfolders: [{path: /a}]\n", Change{OnBattery: on(false)}, "on_battery: false # x\nfolders: [{path: /a}]\n"},
		"battery, the same":  {"folders: [{path: /a}]\n", Change{OnBattery: on(true)}, "folders: [{path: /a}]\n"},
		"battery, not there": {"folders: [{path: /a}]\n", Change{OnBattery: on(false)}, "folders: [{path: /a}]\n\n" + OnBatterySetting(false)},
		"cloud, with a mark": {"\ufefffolders: [{path: /a}]\ncloud_files: false\n", Change{CloudFiles: on(true)}, "\ufefffolders: [{path: /a}]\ncloud_files: true\n"},

		"mail, not there": {"folders: [{path: /a}]\n", mail("me@example.com", "", "mail.example.com", 0, "me"),
			"folders: [{path: /a}]\n\nalert:\n  mail_to: 'me@example.com'\n  smtp_host: 'mail.example.com'\n  smtp_user: 'me'\n"},
		"mail, as suggested": {"folders: [{path: /a}]\nalert:\n  no_success_for: 3d\n  #mail_to: me@example.com\n", mail("a@b.c", "d@b.c", "b.c", 465, "x y"),
			"folders: [{path: /a}]\nalert:\n  no_success_for: 3d\n  mail_to: 'a@b.c'\n  mail_from: 'd@b.c'\n  smtp_host: 'b.c'\n  smtp_port: 465\n  smtp_user: 'x y'\n  #mail_to: me@example.com\n"},
		"mail, all in one": {"{folders: [{path: /a}], TARGET, alert: {}}", mail("a@b.c", "", "b.c", 0, ""), "{folders: [{path: /a}], TARGET, alert: {mail_to: 'a@b.c', smtp_host: 'b.c'}}"},
		"mail, empty":      {"alert: # none\nfolders: [{path: /a}]\n", mail("a@b.c", "", "b.c", 0, ""), "alert: {mail_to: 'a@b.c', smtp_host: 'b.c'} # none\nfolders: [{path: /a}]\n"},
		"mail, changed": {"alert:\n  # me\n  mail_to: \"a@b.c\" # mine\n  smtp_port: 465 # odd\n  smtp_host: b.c\n  smtp_user: u\n\nfolders: [{path: /a}]\n", mail("z@b.c", "", "b.c", 0, "v"),
			"alert:\n  # me\n  mail_to: \"z@b.c\" # mine\n  smtp_host: b.c\n  smtp_user: 'v'\n\nfolders: [{path: /a}]\n"},
		"mail, the same": {"alert: {mail_to: a@b.c, smtp_host: b.c}\nfolders: [{path: /a}]\n", mail("a@b.c", "", "b.c", 0, ""), "alert: {mail_to: a@b.c, smtp_host: b.c}\nfolders: [{path: /a}]\n"},
		"mail, off": {"alert:\n  mail_to: a@b.c\n  no_success_for: 2d\n  smtp_host: b.c\n  # the end\n\nfolders: [{path: /a}]\n", Change{Mail: &MailChange{To: "a@b.c"}},
			"alert:\n  no_success_for: 2d\n  # the end\n\nfolders: [{path: /a}]\n"},
		"mail, off in a row":   {"alert: {mail_to: a@b.c, smtp_host: b.c, no_success_for: 2d}\nfolders: [{path: /a}]\n", Change{Mail: &MailChange{}}, "alert: {no_success_for: 2d}\nfolders: [{path: /a}]\n"},
		"mail, off and alone":  {"alert:\n  mail_to: a@b.c\n  smtp_host: b.c\nfolders: [{path: /a}]\n", Change{Mail: &MailChange{}}, "alert:\nfolders: [{path: /a}]\n"},
		"mail, off already":    {"folders: [{path: /a}]\n", Change{Mail: &MailChange{}}, "folders: [{path: /a}]\n"},
		"mail, with an anchor": {"alert: {mail_to: &x a@b.c, smtp_host: b.c, smtp_user: *x}\nfolders: [{path: /a}]\n", mail("z@b.c", "", "b.c", 0, "a@b.c"), ""},

		"photos, as suggested": {"folders: [{path: /a}]\n" + PhotosSetting("darwin"), photosTo(true, 10, 10), "folders: [{path: /a}]\n" + strings.Replace(PhotosSetting("darwin"), "enabled: false", "enabled: true", 1)},
		"photos, not there":    {"folders: [{path: /a}]\n", photosTo(true, 10, 8), "folders: [{path: /a}]\n\n" + photosSetting(true, "10GB", "8GB")},
		"photos, all in one":   {"{folders: [{path: /a}], TARGET}", photosTo(true, 1, 5), "{folders: [{path: /a}], TARGET, photos: {enabled: true, every: 24h, portion: 1GB, keep_free: 5GB}}"},
		"photos, empty":        {"photos: # mine\nfolders: [{path: /a}]\n", photosTo(true, 10, 10), "photos: {enabled: true, every: 24h, portion: 10GB, keep_free: 10GB} # mine\nfolders: [{path: /a}]\n"},
		"photos, sizes": {"photos:\n  enabled: yes # on\n  portion: \"5 gb\" # few\n  every: 48h\n\nfolders: [{path: /a}]\n", photosTo(true, 6, 12),
			"photos:\n  enabled: yes # on\n  keep_free: 12GB\n  portion: \"6GB\" # few\n  every: 48h\n\nfolders: [{path: /a}]\n"},
		"photos, the same":          {"photos: {enabled: true, portion: 5 gb}\nfolders: [{path: /a}]\n", photosTo(true, 5, 10), "photos: {enabled: true, portion: 5 gb}\nfolders: [{path: /a}]\n"},
		"photos, in a row":          {"folders: [{path: /a}]\nphotos: {enabled: false}", photosTo(true, 10, 9), "folders: [{path: /a}]\nphotos: {enabled: true, keep_free: 9GB}"},
		"photos, off":               {"photos:\n  enabled: true\n  portion: 5GB\nfolders: [{path: /a}]\n", photosTo(false, 1, 1), "photos:\n  enabled: false\n  portion: 5GB\nfolders: [{path: /a}]\n"},
		"photos, off already":       {"folders: [{path: /a}]\n", photosTo(false, 10, 10), "folders: [{path: /a}]\n"},
		"photos, with an anchor":    {"photos: {enabled: &x true}\ncloud_files: *x\nfolders: [{path: /a}]\n", photosTo(false, 10, 10), ""},
		"photos, Windows line ends": {"folders: [{path: /a}]\r\n", photosTo(true, 10, 10), "folders: [{path: /a}]\r\n\r\n" + strings.ReplaceAll(photosSetting(true, "10GB", "10GB"), "\n", "\r\n")},

		"retention": {"retention:\n  keep_all: 90d # x\n  keep_monthly: 12\nfolders: [{path: /a}]\n", keep(30, 6),
			"retention:\n  keep_all: 30d # x\n  keep_monthly: 6\nfolders: [{path: /a}]\n"},
		"retention, only the months": {"retention: {keep_all: 2160h, keep_monthly: 12}\nfolders: [{path: /a}]\n", keep(90, 0), "retention: {keep_all: 2160h, keep_monthly: 0}\nfolders: [{path: /a}]\n"},
		"retention, a part":          {"retention:\n  keep_all: 90d\n\nfolders: [{path: /a}]\n", keep(90, 24), "retention:\n  keep_all: 90d\n  keep_monthly: 24\n\nfolders: [{path: /a}]\n"},
		"retention, not there": {"folders: [{path: /a}]\n", keep(30, 6), "folders: [{path: /a}]\n\n" +
			"# Keep every backup for this long, and one a month for so many months after that.\nretention:\n  keep_all: 30d\n  keep_monthly: 6\n"},
		"retention, all in one":     {"{folders: [{path: /a}], TARGET}", keep(30, 12), "{folders: [{path: /a}], TARGET, retention: {keep_all: 30d}}"},
		"retention, empty":          {"retention: # x\nfolders: [{path: /a}]\n", keep(30, 12), "retention: {keep_all: 30d} # x\nfolders: [{path: /a}]\n"},
		"retention, the default":    {"folders: [{path: /a}]\n", keep(90, 12), "folders: [{path: /a}]\n"},
		"retention, with an anchor": {"retention: {keep_monthly: &x 4}\nthreads: *x\nfolders: [{path: /a}]\n", keep(90, 5), ""},

		"a lone return": {"# a\rfolders: [{path: /a}]\n", Change{CloudFiles: on(true)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			with := func(s string) string {
				if s == "" {
					return ""
				}
				if strings.Contains(s, "TARGET") {
					return strings.ReplaceAll(s, "TARGET", strings.TrimSpace(target))
				}
				end := "\n"
				if strings.Contains(s, "\r\n") {
					end = "\r\n"
				}
				head, mark := strings.TrimSpace(target)+end, "\ufeff"
				if rest, ok := strings.CutPrefix(s, mark); ok {
					return mark + head + rest
				}
				return head + s
			}
			got, err := Edit([]byte(with(tc.before)), tc.change)
			byHand := (*ByHandError)(nil)
			if tc.after == "" {
				if got != nil || !errors.As(err, &byHand) {
					t.Fatalf("not refused: %v\n%s", err, got)
				}
				return
			}
			if err != nil || string(got) != with(tc.after) {
				t.Errorf("%v, got\n%s\nwant\n%s", err, got, with(tc.after))
			}
		})
	}
}

// The target may be written in any way too, or not at all.
func TestEditTarget(t *testing.T) {
	const to = "sftp://me@example.com/it's #1"
	for name, tc := range map[string]struct{ before, target, after string }{
		"in one line":         {"{target: /x, folders: [{path: /a}]}\n", to, "{target: 'sftp://me@example.com/it''s #1', folders: [{path: /a}]}\n"},
		"not there":           {"folders: [{path: /a}]\n", to, "folders: [{path: /a}]\n\ntarget: 'sftp://me@example.com/it''s #1'\n"},
		"not there, one line": {"{folders: [{path: /a}]}", "/y", "{folders: [{path: /a}], target: /y}"},
		"empty":               {"target: # where\nfolders: [{path: /a}]\n", "/y", "target: /y # where\nfolders: [{path: /a}]\n"},
		"single quotes":       {"target: 'it''s' # where\nfolders: [{path: /a}]\n", to, "target: 'sftp://me@example.com/it''s #1' # where\nfolders: [{path: /a}]\n"},
		"double quotes":       {"target: \"/x\"\nfolders: [{path: /a}]\n", `C:\b "c"`, "target: \"C:\\\\b \\\"c\\\"\"\nfolders: [{path: /a}]\n"},
		"Windows line ends":   {"folders: [{path: /a}]\r\ntarget: /x\r\n", "/y", "folders: [{path: /a}]\r\ntarget: /y\r\n"},
		"the same":            {"target:   \"/x\"\nfolders: [{path: /a}]\n", "/x", "target:   \"/x\"\nfolders: [{path: /a}]\n"},
		"with an anchor":      {"target: &x /x\nfolders: [{path: *x}]\n", "/y", ""},
		"lines of its own":    {"target: |-\n  /x\nfolders: [{path: /a}]\n", "/y", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Edit([]byte(tc.before), Change{Target: &tc.target})
			if byHand := (*ByHandError)(nil); tc.after == "" {
				if got != nil || !errors.As(err, &byHand) {
					t.Fatalf("not refused: %v\n%s", err, got)
				}
				return
			}
			if err != nil || string(got) != tc.after {
				t.Fatalf("%v, got\n%s\nwant\n%s", err, got, tc.after)
			}
			if f, err := decode(got); err != nil || f.Target != tc.target {
				t.Errorf("%v, the target is %q", err, f.Target)
			}
		})
	}
}

func TestEditTellsWhere(t *testing.T) {
	text := target + "exclude: [a]\nfolders:\n  - path: &p /a\n    exclude: &x [b]\n  - path: /b\n    exclude: *x\n"
	_, err := Edit([]byte(text), Change{ExcludeIn: map[string]Rules{"/b": {Add: []string{"c"}}}})
	byHand := (*ByHandError)(nil)
	if !errors.As(err, &byHand) || byHand.Line != 7 || !strings.Contains(err.Error(), "line 7") {
		t.Errorf("%v", err)
	}
	if _, err := Edit([]byte(text), Change{Remove: []string{"/c"}}); !errors.Is(err, ErrNoSuchFolder) {
		t.Errorf("an unknown folder: %v", err)
	}
	if _, err := Edit([]byte("folders: nonsense"), Change{}); err == nil {
		t.Error("what cannot be read was changed")
	}
}

// The configurations that setup and import write are changed without a refusal.
func TestEditSuggested(t *testing.T) {
	for _, system := range []string{"darwin", "windows", "linux"} {
		text := []byte(target + "folders:\n  - path: ~/Documents\n    every: 4h\n\n" + SuggestedExcludes(system) + "\n" + CloudFilesSetting(false) + "\n" + ThreadsSetting(0))
		w, err := ReadWritten(text)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Edit(text, Change{Exclude: Rules{Remove: w.Exclude}, CloudFiles: on(true)})
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(text)) {
			if isComment(line) && !bytes.Contains(got, []byte(line)) {
				t.Errorf("%s: lost %q", system, line)
			}
		}
		if again, err := ReadWritten(got); err != nil || len(again.Exclude) > 0 || !again.CloudFiles {
			t.Errorf("%s: %+v, %v", system, again, err)
		}
		if got, err = Edit(got, Change{Exclude: Rules{Add: w.Exclude}}); err != nil {
			t.Fatal(err)
		}
		if again, err := ReadWritten(got); err != nil || !slices.Equal(again.Exclude, w.Exclude) {
			t.Errorf("%s: %q, %v", system, again.Exclude, err)
		}
	}
}

// A rule that comes and goes leaves nothing.
func TestEditBackAndForth(t *testing.T) {
	before := target + "exclude:\n  # Mine\n  - a\nfolders:\n  - path: /a\n"
	text := []byte(before)
	for range 3 {
		for _, c := range []Change{{Exclude: Rules{Add: []string{"b", "c"}}}, {Exclude: Rules{Remove: []string{"b", "c"}}}} {
			var err error
			if text, err = Edit(text, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	if string(text) != before {
		t.Errorf("got\n%s", text)
	}
}

// intended is what a change means, written without Edit.
func intended(w Written, c Change) Written {
	rules := func(now []string, r Rules) []string {
		var all []string
		for _, rule := range now {
			if !slices.Contains(r.Remove, rule) {
				all = append(all, rule)
			}
		}
		for _, rule := range r.Add {
			if !slices.Contains(all, rule) {
				all = append(all, rule)
			}
		}
		return all
	}
	out := Written{Exclude: rules(w.Exclude, c.Exclude), CloudFiles: w.CloudFiles}
	for _, f := range w.Folders {
		if slices.Contains(c.Remove, f.Path) {
			continue
		}
		if every, ok := c.Every[f.Path]; ok {
			f.Every = every
		}
		f.Exclude = rules(f.Exclude, c.ExcludeIn[f.Path])
		out.Folders = append(out.Folders, f)
	}
	for _, f := range c.Add {
		f.Exclude = rules(nil, Rules{Add: f.Exclude})
		out.Folders = append(out.Folders, f)
	}
	if c.CloudFiles != nil {
		out.CloudFiles = *c.CloudFiles
	}
	return out
}

func spelled(w Written) string {
	text := fmt.Sprintf("%q %v", w.Exclude, w.CloudFiles)
	for _, f := range w.Folders {
		text += fmt.Sprintf(" {%q %q %q}", f.Path, f.Every, f.Exclude)
	}
	return text
}

// isPart tells whether all of small is in large, in the same order.
func isPart(small, large []byte) bool {
	for _, c := range large {
		if len(small) > 0 && small[0] == c {
			small = small[1:]
		}
	}
	return len(small) == 0
}

// checkPhotos compares the setting photos before and after a change with what was meant.
func checkPhotos(t *testing.T, text, got []byte, before, after *photos, c PhotosChange) {
	t.Helper()
	is := func(p *photos) (on bool, every, portion, keepFree string) {
		if p == nil {
			return false, "", "", ""
		}
		return p.Enabled != nil && *p.Enabled, p.Every, p.Portion, p.KeepFree
	}
	_, hadEvery, hadPortion, hadKeepFree := is(before)
	on, every, portion, keepFree := is(after)
	good := on == c.Enabled && (every == hadEvery || before == nil)
	if c.Enabled {
		good = good && isSize(portion, defaultPortion, c.Portion) && isSize(keepFree, defaultKeepFree, c.KeepFree)
	} else {
		good = good && portion == hadPortion && keepFree == hadKeepFree
	}
	if !good {
		t.Fatalf("photos are not as was meant:\n%s\n%s", text, got)
	}
}

// checkEdit makes a change and compares what comes out with what was meant. It tells whether
// the change was made.
func checkEdit(t *testing.T, text []byte, c Change) bool {
	t.Helper()
	before, err := ReadWritten(text)
	if err != nil {
		return false
	}
	got, err := Edit(text, c)
	byHand := (*ByHandError)(nil)
	if errors.As(err, &byHand) || errors.Is(err, ErrNoSuchFolder) {
		if got != nil {
			t.Fatalf("refused, and changed: %s", got)
		}
		return false
	} else if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	after, err := ReadWritten(got)
	if want := intended(before, c); err != nil || spelled(after) != spelled(want) {
		t.Fatalf("%v\nbefore:\n%s\nafter:\n%s\ngot  %s\nwant %s", err, text, got, spelled(after), spelled(want))
	}
	a, _ := decode(text)
	b, _ := decode(got)
	a.Folders, b.Folders, a.Exclude, b.Exclude, a.CloudFiles, b.CloudFiles = nil, nil, nil, nil, false, false
	if c.Photos != nil {
		checkPhotos(t, text, got, a.Photos, b.Photos, *c.Photos)
		a.Photos, b.Photos = nil, nil
	}
	if c.OnBattery != nil {
		if b.onBattery() != *c.OnBattery {
			t.Fatalf("on_battery is not as was meant:\n%s\n%s", text, got)
		}
		a.OnBattery, b.OnBattery = nil, nil
	}
	if k := c.Retention; k != nil {
		if kept := retentionOf(t, b); kept != (Retention{k.KeepAllDays, k.KeepMonthly}) {
			t.Fatalf("the retention is not as was meant: %+v\n%s\n%s", kept, text, got)
		}
		b.Retention = a.Retention
	}
	if m := c.Mail; m != nil {
		if !m.Enabled {
			m = &MailChange{}
		}
		if b.Alert.MailTo != m.To || b.Alert.MailFrom != m.From || b.Alert.SMTPHost != m.Host || b.Alert.SMTPPort != m.Port || b.Alert.SMTPUser != m.User {
			t.Fatalf("the mail is not as was meant:\n%s\n%s", text, got)
		}
		a.Alert.NoSuccessFor, b.Alert = b.Alert.NoSuccessFor, a.Alert
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("other settings have changed:\n%s\n%s", text, got)
	}
	adds := len(c.Add)+len(c.Exclude.Add)+len(c.Every) > 0 || c.CloudFiles != nil || c.OnBattery != nil || c.Photos != nil || c.Retention != nil || c.Mail != nil
	removes := len(c.Remove)+len(c.Exclude.Remove)+len(c.Every) > 0 || c.CloudFiles != nil || c.OnBattery != nil || c.Photos != nil || c.Retention != nil || c.Mail != nil
	for _, r := range c.ExcludeIn {
		adds, removes = adds || len(r.Add) > 0, removes || len(r.Remove) > 0
	}
	if !removes && !isPart(text, got) {
		t.Fatalf("something was lost:\n%s\n%s", text, got)
	}
	if !adds && !isPart(got, text) {
		t.Fatalf("something was added:\n%s\n%s", text, got)
	}
	return true
}

// retentionOf is what f says, with the defaults.
func retentionOf(t *testing.T, f file) Retention {
	t.Helper()
	all, err := parseDuration(f.Retention.KeepAll, defaultKeepAll)
	if err != nil {
		t.Fatal(err)
	}
	months := defaultKeepMonthly
	if n := f.Retention.KeepMonthly; n != nil {
		months = *n
	}
	return Retention{int(all / day), months}
}

// Configurations in many styles, with many changes. Each line that is not about what is changed
// must be there afterwards, byte for byte.
func TestEditManyStyles(t *testing.T) {
	names := []string{"~/Documents", "/a b", "~", "/é 👩‍👧", "/it's", "/x: #1", "~/a,b", "/[x]"}
	rules := []string{"*.iso", "node_modules", "~/Library/Caches", "a, b", "it's", "#x", "x # y", "[a]", "{b}", "- c", "a: b", "\"q\"", "ünï", "\\d"}
	made, tried := 0, 0
	for seed := range uint64(1500) {
		r := rand.New(rand.NewPCG(seed, 1))
		chance := func(n int) bool { return r.IntN(n) == 0 }
		pick := func(from []string, most int) []string {
			all := slices.Clone(from)
			r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
			return all[:r.IntN(min(most, len(all))+1)]
		}
		scalar := func(s string) string {
			switch r.IntN(3) {
			case 0:
				return doubleQuoted(s)
			case 1:
				if p := quote(s); p == s && !chance(3) {
					return p
				}
			}
			return singleQuoted(s)
		}
		number := 0
		var fixed []string // what must stay
		note := func(indent string) string {
			number++
			text := fmt.Sprintf("%s# note %d: 'it' [is] {\t} - x", indent, number)
			fixed = append(fixed, text)
			return text + "\n"
		}
		maybe := func(indent string) string {
			switch r.IntN(6) {
			case 0:
				return note(indent)
			case 1:
				return "\n"
			}
			return ""
		}
		row := func(items []string) string {
			if chance(3) && len(items) > 0 {
				var b strings.Builder
				b.WriteString("[\n")
				for i, item := range items {
					b.WriteString("        " + item)
					if i < len(items)-1 || chance(2) {
						b.WriteString(",")
					}
					if chance(3) {
						b.WriteString(" # ], 'x")
					}
					b.WriteString("\n")
				}
				return b.String() + "      ]"
			}
			return "[" + strings.Join(items, []string{",", ", ", " , "}[r.IntN(3)]) + []string{"", " "}[r.IntN(2)] + "]"
		}
		list := func(indent string, rules []string) string {
			items := make([]string, len(rules))
			for i, rule := range rules {
				items[i] = scalar(rule)
			}
			if chance(2) || len(items) == 0 && chance(2) {
				return " " + row(items) + "\n"
			}
			var b strings.Builder
			b.WriteString([]string{"\n", " # x\n"}[r.IntN(2)])
			for _, item := range items {
				b.WriteString(maybe(indent) + indent + "- " + item + []string{"", " # y", " "}[r.IntN(3)] + "\n")
			}
			return b.String()
		}
		paths := pick(names, 4)
		if len(paths) == 0 {
			paths = names[:1]
		}
		var b strings.Builder
		b.WriteString(target + maybe(""))
		global := pick(rules, 5)
		excludes := ""
		if chance(4) {
			global = nil
		} else {
			excludes = "exclude:" + list([]string{"", "  ", "    "}[r.IntN(3)], global) + maybe("")
		}
		first := chance(2)
		if first {
			b.WriteString(excludes)
		}
		own := map[string][]string{}
		if chance(4) {
			items := make([]string, len(paths))
			for i, path := range paths {
				items[i] = "{path: " + scalar(path) + []string{"", ", every: 4h", ", every: \"36h\""}[r.IntN(3)] + "}"
			}
			b.WriteString("folders: " + row(items) + "\n")
		} else {
			b.WriteString("folders:\n")
			indent, gap := []string{"", "  ", "   "}[r.IntN(3)], []string{" ", "   "}[r.IntN(2)]
			inner := indent + " " + gap
			for _, path := range paths {
				b.WriteString(maybe(indent) + indent + "-" + gap + "path: " + scalar(path) + "\n")
				if chance(2) {
					b.WriteString(inner + "every: '4h' # z\n")
				}
				if chance(2) {
					own[path] = pick(rules, 3)
					b.WriteString(inner + "exclude:" + list(inner+[]string{"", "  "}[r.IntN(2)], own[path]))
				}
			}
		}
		if !first {
			b.WriteString(excludes)
		}
		b.WriteString(maybe("") + "threads: 2 # few\nalert: {no_success_for: 5d}\n" + maybe(""))
		if chance(2) {
			b.WriteString("cloud_files: " + []string{"yes", "false"}[r.IntN(2)] + " # clouds\n")
		}
		text := b.String()
		if chance(3) {
			text = strings.TrimRight(text, "\n")
		}
		if chance(4) {
			text = strings.ReplaceAll(text, "\n", "\r\n")
		}
		fixed = append(fixed, strings.TrimSpace(target), "threads: 2 # few", "alert: {no_success_for: 5d}")

		c := Change{Every: map[string]string{}, ExcludeIn: map[string]Rules{}}
		c.Exclude = Rules{Add: pick(append(rules, "new"), 3), Remove: pick(global, 3)}
		if len(paths) > 1 && chance(2) {
			c.Remove = paths[:1+r.IntN(len(paths)-1)]
		}
		for _, path := range paths[len(c.Remove):] {
			if chance(2) {
				c.Every[path] = "7d"
			}
			if chance(2) {
				c.ExcludeIn[path] = Rules{Add: pick(rules, 2), Remove: pick(own[path], 2)}
			}
		}
		if chance(2) {
			c.Add = []NewFolder{{"/new: one", "1h", pick(rules, 2)}}
		}
		if chance(3) {
			c.CloudFiles = on(chance(2))
		}
		if _, err := ReadWritten([]byte(text)); err != nil {
			t.Fatalf("the test wrote nonsense: %v\n%s", err, text)
		}
		tried++
		if !checkEdit(t, []byte(text), c) {
			t.Logf("refused:\n%s\n%+v", text, c)
			continue
		}
		made++
		got, _ := Edit([]byte(text), c)
		lines := strings.Split(strings.ReplaceAll(string(got), "\r\n", "\n"), "\n")
		for _, line := range fixed {
			// A note further in than the folder above it belongs to that.
			if !slices.Contains(lines, line) && (len(c.Remove) == 0 || !strings.HasPrefix(line, " ")) {
				t.Fatalf("lost %q:\n%s\n%s", line, text, got)
			}
		}
		if bytes.Count(got, []byte("\r\n")) != bytes.Count(got, []byte("\n")) && strings.Contains(text, "\r\n") {
			t.Fatalf("mixed ends of lines:\n%q", got)
		}
	}
	if made != tried {
		t.Errorf("only %d of %d were changed", made, tried)
	}
}

// Any text at all: it is changed as was meant, or not at all.
func FuzzEdit(f *testing.F) {
	for _, text := range []string{
		"exclude: &x [a, 'b', \"c\"]\nfolders:\n  - path: ~\n    exclude: *x\n",
		"exclude:\n  - |\n    a\n    # b\n  - >-\n    c\nfolders: [{path: /a, every: 4h}, {\"path\":\"/b\"}]\n",
		"folders:\n- &f\n  path: /a\n- <<: *f\n  path: /b\n  ? exclude\n  : [!!str a]\n---\nx: y\n",
		"photos: {enabled: no, portion: '5GB'}\nfolders: [{path: /a}]\n",
		"photos:\n  # x\n  keep_free: 6 gb\n  enabled: true\nfolders: [{path: /a}]\n",
		"alert:\n  # x\n  mail_to: a@b.c\n\n  smtp_host: 'x'\n  smtp_port: 25\nfolders: [{path: /a}]\n",
		"retention:\n  # x\n  keep_monthly: 0x10\nfolders: [{path: /a}]\n",
		"{folders: [{path: /a,},], exclude: [a b, 'c'\n,d]}",
		"\ufeff# c\r\nfolders:\r\n-\tpath: /a\r\n  every: !!str 4h\r\n  exclude:\r\n  - a\r\n",
	} {
		f.Add(target+text, "a", "/a", "new")
		f.Add(target+text, "c", "~", "/b")
	}
	f.Fuzz(func(t *testing.T, text, rule, path, new string) {
		for _, c := range []Change{
			{Exclude: Rules{Add: []string{new}}},
			{Exclude: Rules{Remove: []string{rule}}},
			{Every: map[string]string{path: "1h"}},
			{ExcludeIn: map[string]Rules{path: {Add: []string{new}}}},
			{ExcludeIn: map[string]Rules{path: {Remove: []string{rule}}}},
			{Add: []NewFolder{{"/new", "1h", []string{"x"}}}},
			{Remove: []string{path}},
			{CloudFiles: on(true)},
			{OnBattery: on(false)},
			{Photos: &PhotosChange{true, 7, 8}},
			{Photos: &PhotosChange{Enabled: false}},
			{Mail: &MailChange{Enabled: true, To: "a@b.c", Host: new, Port: 25, User: rule}},
			{Mail: &MailChange{}},
			{Retention: &RetentionChange{7, 0}},
		} {
			checkEdit(t, []byte(text), c)
		}
	})
}
