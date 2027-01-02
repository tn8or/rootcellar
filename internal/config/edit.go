// SPDX-License-Identifier: MPL-2.0

package config

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Change is what a person wants to have different in a configuration. Folders and rules are
// named as they are written there, such as "~/Documents".
type Change struct {
	Add        []NewFolder       `json:"add"`
	Remove     []string          `json:"remove"`     // folders
	Every      map[string]string `json:"every"`      // by folder
	Exclude    Rules             `json:"exclude"`    // for all folders
	ExcludeIn  map[string]Rules  `json:"excludeIn"`  // by folder
	CloudFiles *bool             `json:"cloudFiles"` // nil to leave it
	OnBattery  *bool             `json:"onBattery"`  // nil to leave it
	Photos     *PhotosChange     `json:"photos"`     // nil to leave it
	Mail       *MailChange       `json:"mail"`       // nil to leave it
	Retention  *RetentionChange  `json:"retention"`  // nil to leave it
	// Target is nil to leave it. The page for folders cannot change it.
	Target *string `json:"-"`
}

// PhotosChange is how the Photos library should be backed up. The sizes are in whole gigabytes,
// and do not count if it is turned off. Those in the configuration then stay as they are.
type PhotosChange struct {
	Enabled  bool `json:"enabled"`
	Portion  int  `json:"portion"`
	KeepFree int  `json:"keepFree"`
}

// RetentionChange is how long backups are kept, in all folders, as in Retention.
type RetentionChange struct {
	KeepAllDays int `json:"keepAllDays"`
	KeepMonthly int `json:"keepMonthly"`
}

// MailChange is who gets mail about problems, and how it is sent. What is empty is taken out of
// the configuration, and so is all of it if it is turned off.
type MailChange struct {
	Enabled bool   `json:"enabled"`
	To      string `json:"to"`
	From    string `json:"from"` // "" for the same as To
	Host    string `json:"host"`
	Port    int    `json:"port"` // 0 for the usual one
	User    string `json:"user"` // "" if the server needs no login
	// Password is not for the configuration, and Edit does not look at it. "" keeps the one
	// that is stored.
	Password string `json:"password"`
}

// Rules are exclude rules to add and to remove.
type Rules struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
}

// NewFolder is a folder to add.
type NewFolder struct {
	Path    string   `json:"path"`
	Every   string   `json:"every"` // "" for the default
	Exclude []string `json:"exclude"`
}

// Written is the part of a configuration that Change is about, as it is written.
type Written struct {
	Exclude    []string
	CloudFiles bool
	Folders    []NewFolder
}

// ReadWritten returns what is written in b.
func ReadWritten(b []byte) (Written, error) {
	m, err := meaningOf(b)
	return m.Written, err
}

// ByHandError means that a configuration is written in a way that Edit cannot change without
// harm to the rest of it.
type ByHandError struct {
	Line int // where; 0 if it is about the whole file
}

func (e *ByHandError) Error() string {
	if e.Line == 0 {
		return "the configuration is written in a way that can only be changed by hand"
	}
	return fmt.Sprintf("line %d of the configuration is written in a way that can only be changed by hand", e.Line)
}

// ErrNoSuchFolder means that a Change names a folder that is not in the configuration.
var ErrNoSuchFolder = errors.New("the folder is not in the configuration")

// Edit returns text with the change, and every byte outside it as it was. The file belongs to
// a person, with comments and a style of their own, so nothing is written anew. After each
// step, what the whole text means is compared with what it should mean. If that differs, as
// where two lists are the same by an anchor, the error is a *ByHandError.
//
// Comments above what is removed are kept, as they may be about more than that, and so are
// those below a rule. The app's own heading goes with the last rule below it.
func Edit(text []byte, change Change) ([]byte, error) {
	m, err := meaningOf(text)
	if err != nil {
		return nil, err
	}
	e := &editor{text: text, means: m}
	if !utf8.Valid(text) || hasOddBreaks(text) {
		return nil, &ByHandError{}
	}
	if err := e.parse(); err != nil {
		return nil, err
	}
	for _, path := range sortedKeys(change.Every) {
		if err := e.setEvery(path, change.Every[path]); err != nil {
			return nil, err
		}
	}
	if err := e.changeRules("", change.Exclude); err != nil {
		return nil, err
	}
	for _, path := range sortedKeys(change.ExcludeIn) {
		if path == "" { // which would be all folders
			return nil, ErrNoSuchFolder
		}
		if err := e.changeRules(path, change.ExcludeIn[path]); err != nil {
			return nil, err
		}
	}
	// Before the others are removed, so that the list is never empty.
	for _, f := range change.Add {
		if err := e.addFolder(f); err != nil {
			return nil, err
		}
	}
	for _, path := range change.Remove {
		if err := e.removeFolder(path); err != nil {
			return nil, err
		}
	}
	if c := change.CloudFiles; c != nil && *c != e.means.CloudFiles {
		if err := e.setCloudFiles(*c); err != nil {
			return nil, err
		}
	}
	if on := change.OnBattery; on != nil && *on != e.means.rest.onBattery() {
		if err := e.setSwitch("on_battery", *on, OnBatterySetting(*on), func(m *meaning) { m.rest.OnBattery = on }); err != nil {
			return nil, err
		}
	}
	if change.Photos != nil {
		if err := e.setPhotos(*change.Photos); err != nil {
			return nil, err
		}
	}
	if change.Retention != nil {
		if err := e.setRetention(*change.Retention); err != nil {
			return nil, err
		}
	}
	if change.Mail != nil {
		if err := e.setMail(*change.Mail); err != nil {
			return nil, err
		}
	}
	if t := change.Target; t != nil && *t != e.means.rest.Target {
		if err := e.setTarget(*t); err != nil {
			return nil, err
		}
	}
	return e.text, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// hasOddBreaks finds what YAML counts as the end of a line and an editor may not.
func hasOddBreaks(text []byte) bool {
	rest := bytes.ReplaceAll(text, []byte("\r\n"), nil)
	return bytes.ContainsAny(rest, "\r\u0085\u2028\u2029")
}

// meaning is all that a configuration says, without how it is written.
type meaning struct {
	Written
	rest file // the other settings
}

func meaningOf(text []byte) (meaning, error) {
	f, err := decode(text)
	if err != nil {
		return meaning{}, err
	}
	m := meaning{Written: Written{Exclude: slices.Clip(f.Exclude), CloudFiles: f.CloudFiles}}
	for i, in := range f.Folders {
		path, err := folderPath(in.Path)
		if err != nil {
			return meaning{}, fmt.Errorf("folders[%d].path: %w", i, err)
		}
		m.Folders = append(m.Folders, NewFolder{path, in.Every, slices.Clip(in.Exclude)})
	}
	f.Folders, f.Exclude, f.CloudFiles = nil, nil, false
	m.rest = f
	return m, nil
}

func (m *meaning) same(other meaning) bool {
	sameFolder := func(a, b NewFolder) bool {
		return a.Path == b.Path && a.Every == b.Every && slices.Equal(a.Exclude, b.Exclude)
	}
	return m.CloudFiles == other.CloudFiles && slices.Equal(m.Exclude, other.Exclude) &&
		slices.EqualFunc(m.Folders, other.Folders, sameFolder) && reflect.DeepEqual(m.rest, other.rest)
}

// editor changes a text step by step.
type editor struct {
	text  []byte
	means meaning
	root  *yaml.Node // the mapping of the whole text
	lines []int      // where each line begins, and the end of the text
	limit int        // the first line after the first document
}

func (e *editor) parse() error {
	var doc yaml.Node
	if err := yaml.Unmarshal(e.text, &doc); err != nil {
		return err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return &ByHandError{}
	}
	e.root = doc.Content[0]
	e.lines = []int{0}
	for i, c := range e.text {
		if c == '\n' && i+1 < len(e.text) {
			e.lines = append(e.lines, i+1)
		}
	}
	e.lines = append(e.lines, len(e.text))
	e.limit = len(e.lines)
	for n := e.root.Line + 1; n < len(e.lines); n++ {
		if line := e.line(n); strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...") {
			e.limit = n
			break
		}
	}
	return nil
}

// step puts new in place of the text from one place to another, and checks that only what
// means does to the meaning has changed. line is where the person should look if not.
func (e *editor) step(line, from, to int, new string, means func(*meaning)) error {
	text := slices.Concat(e.text[:from], []byte(new), e.text[to:])
	want := e.means
	want.Exclude, want.Folders = slices.Clone(want.Exclude), slices.Clone(want.Folders)
	means(&want)
	got, err := meaningOf(text)
	if err != nil || !want.same(got) {
		return &ByHandError{line}
	}
	e.text, e.means = text, got
	return e.parse()
}

// Lines are counted from 1, as in yaml.Node. line returns one without its end.
func (e *editor) line(n int) string {
	return strings.TrimRight(string(e.text[e.start(n):e.start(n+1)]), "\r\n")
}

// start returns where a line begins, or the end of the text.
func (e *editor) start(n int) int { return e.lines[min(n, len(e.lines))-1] }

// offset returns where a node begins. Columns count characters.
func (e *editor) offset(n *yaml.Node) int {
	at := e.start(n.Line)
	if at == 0 && bytes.HasPrefix(e.text, []byte("\ufeff")) {
		at = len("\ufeff")
	}
	for range n.Column - 1 {
		_, size := utf8.DecodeRune(e.text[at:])
		at += size
	}
	return at
}

// lineEnd is how the lines of the text end.
func (e *editor) lineEnd() string {
	if first, _, _ := bytes.Cut(e.text, []byte("\n")); bytes.HasSuffix(first, []byte("\r")) {
		return "\r\n"
	}
	return "\n"
}

// linesBefore returns where to put new lines so that they come before line n, and the lines
// as they must be there. Each of them ends with \n.
func (e *editor) linesBefore(n int, lines string) (at int, text string) {
	at = e.start(n)
	lines = strings.ReplaceAll(lines, "\n", e.lineEnd())
	if at > 0 && e.text[at-1] != '\n' { // the last line has no end, and so it stays
		lines = e.lineEnd() + strings.TrimSuffix(lines, e.lineEnd())
	}
	return at, lines
}

func indentOf(line string) string { return line[:len(line)-len(strings.TrimLeft(line, " \t"))] }

func isComment(line string) bool { return strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") }

func isEmpty(line string) bool { return strings.TrimLeft(line, " \t") == "" }

// isDash tells whether an item of a list begins in the line.
func isDash(line string) bool {
	rest, ok := strings.CutPrefix(strings.TrimLeft(line, " \t"), "-")
	return ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t')
}

func isFlow(n *yaml.Node) bool { return n.Style&yaml.FlowStyle != 0 }

// dashLine returns the line where an item of a list begins. Only comments and empty lines can
// be between the dash and the item.
func (e *editor) dashLine(item *yaml.Node) (int, bool) {
	n := item.Line
	for ; n >= 1 && !isDash(e.line(n)); n-- {
		if n < item.Line && !isComment(e.line(n)) && !isEmpty(e.line(n)) {
			return 0, false
		}
	}
	return n, n >= 1
}

// after returns the first line after what begins in line n. next is the line where the next
// thing begins. Comments before that belong to it, unless they are further in than indent.
func (e *editor) after(n, next int, indent string) int {
	end := e.afterAlone(n, next)
	for end < next && isComment(e.line(end)) && len(indentOf(e.line(end))) > len(indent) {
		end++
	}
	return end
}

// afterAlone is after without any comment.
func (e *editor) afterAlone(n, next int) int {
	for next > n+1 && (isEmpty(e.line(next-1)) || isComment(e.line(next-1))) {
		next--
	}
	return next
}

// entry is a setting in a mapping.
type entry struct {
	key, value *yaml.Node
	next       int // the line where the next thing begins. Only for what is not in one line with others
}

// find returns the setting with this name. limit is the first line after the mapping.
func find(in *yaml.Node, name string, limit int) (entry, bool) {
	for i := 0; i+1 < len(in.Content); i += 2 {
		if in.Content[i].Value != name {
			continue
		}
		found := entry{in.Content[i], in.Content[i+1], limit}
		if i+2 < len(in.Content) {
			found.next = in.Content[i+2].Line
		}
		return found, true
	}
	return entry{}, false
}

// inFolder is where a folder is.
type inFolder struct {
	index int
	list  entry
	node  *yaml.Node // the mapping
	next  int
}

// folder finds a folder by its path.
func (e *editor) folder(path string) (inFolder, error) {
	i := slices.IndexFunc(e.means.Folders, func(f NewFolder) bool { return f.Path == path })
	if i < 0 {
		return inFolder{}, ErrNoSuchFolder
	}
	list, ok := find(e.root, "folders", e.limit)
	if !ok {
		return inFolder{}, &ByHandError{e.root.Line}
	}
	if list.value.Kind != yaml.SequenceNode || len(list.value.Content) != len(e.means.Folders) {
		return inFolder{}, &ByHandError{list.key.Line}
	}
	f := inFolder{i, list, list.value.Content[i], list.next}
	if !isFlow(list.value) && i+1 < len(list.value.Content) {
		if f.next, ok = e.dashLine(list.value.Content[i+1]); !ok {
			return inFolder{}, &ByHandError{f.node.Line}
		}
	}
	return f, nil
}

// mapping refuses a folder that is an alias of another.
func (f inFolder) mapping() error {
	if f.node.Kind != yaml.MappingNode {
		return &ByHandError{f.node.Line}
	}
	return nil
}

func (e *editor) setEvery(path, every string) error {
	f, err := e.folder(path)
	if err != nil {
		return err
	} else if err := f.mapping(); err != nil {
		return err
	}
	if e.means.Folders[f.index].Every == every {
		return nil
	}
	means := func(m *meaning) { m.Folders[f.index].Every = every }
	if old, ok := find(f.node, "every", f.next); ok {
		return e.setScalar(old, every, means)
	}
	after, ok := find(f.node, "path", f.next)
	if !ok {
		return &ByHandError{f.node.Line}
	}
	return e.addEntry(f.node, after, "every: "+quote(every), means)
}

// addEntry adds a setting to a mapping, after another one that it has.
func (e *editor) addEntry(to *yaml.Node, after entry, text string, means func(*meaning)) error {
	if isFlow(to) {
		return e.addToFlow(to, text, means)
	}
	n := after.next
	for n > after.key.Line+1 && (isEmpty(e.line(n-1)) || isComment(e.line(n-1))) {
		n--
	}
	indent := strings.Repeat(" ", to.Column-1)
	at, lines := e.linesBefore(n, indent+strings.ReplaceAll(text, "\n", "\n"+indent)+"\n")
	return e.step(after.key.Line, at, at, lines, means)
}

func (e *editor) setCloudFiles(on bool) error {
	return e.setSwitch("cloud_files", on, CloudFilesSetting(on), func(m *meaning) { m.CloudFiles = on })
}

// setSwitch turns a setting of its own on or off. long is how it is added, with its comment.
func (e *editor) setSwitch(name string, on bool, long string, means func(*meaning)) error {
	if old, ok := find(e.root, name, e.limit); ok {
		return e.setScalar(old, fmt.Sprint(on), means)
	}
	return e.addSetting(fmt.Sprintf("%s: %v", name, on), long, means)
}

func (e *editor) setTarget(target string) error {
	means := func(m *meaning) { m.rest.Target = target }
	if old, ok := find(e.root, "target", e.limit); ok {
		return e.setScalar(old, target, means)
	}
	line := "target: " + quote(target)
	return e.addSetting(line, line+"\n", means)
}

// setPhotos changes what is different, and no more, so that a size that was left out is still
// the default.
func (e *editor) setPhotos(c PhotosChange) error {
	portion, keepFree := fmt.Sprintf("%dGB", c.Portion), fmt.Sprintf("%dGB", c.KeepFree)
	if e.means.rest.Photos == nil {
		if !c.Enabled {
			return nil
		}
		means := func(m *meaning) {
			m.rest.Photos = &photos{Enabled: &c.Enabled, Every: "24h", Portion: portion, KeepFree: keepFree}
		}
		short := fmt.Sprintf("{enabled: true, every: 24h, portion: %s, keep_free: %s}", portion, keepFree)
		old, ok := find(e.root, "photos", e.limit)
		switch {
		case !ok:
			return e.addSetting("photos: "+short, photosSetting(true, portion, keepFree), means)
		case isNothing(old.value):
			at := e.offset(old.value)
			return e.step(old.key.Line, at, at, " "+short, means)
		}
		return &ByHandError{old.key.Line}
	}

	set := func(name, value string, change func(*photos)) error {
		means := func(m *meaning) {
			now := *m.rest.Photos // not the one that e has
			change(&now)
			m.rest.Photos = &now
		}
		in, ok := find(e.root, "photos", e.limit) // again, as the text has changed
		if !ok {
			return &ByHandError{e.root.Line}
		} else if in.value.Kind != yaml.MappingNode {
			return &ByHandError{in.key.Line}
		}
		if old, ok := find(in.value, name, in.next); ok {
			return e.setScalar(old, value, means)
		}
		after, ok := find(in.value, "enabled", in.next)
		if !ok {
			return &ByHandError{in.key.Line}
		}
		return e.addEntry(in.value, after, name+": "+value, means)
	}
	if now := e.means.rest.Photos.Enabled; now == nil || *now != c.Enabled {
		if err := set("enabled", fmt.Sprint(c.Enabled), func(p *photos) { p.Enabled = &c.Enabled }); err != nil {
			return err
		}
	}
	if !c.Enabled {
		return nil
	}
	if !isSize(e.means.rest.Photos.Portion, defaultPortion, c.Portion) {
		if err := set("portion", portion, func(p *photos) { p.Portion = portion }); err != nil {
			return err
		}
	}
	if !isSize(e.means.rest.Photos.KeepFree, defaultKeepFree, c.KeepFree) {
		return set("keep_free", keepFree, func(p *photos) { p.KeepFree = keepFree })
	}
	return nil
}

// setMail changes what is different. The other settings under alert stay.
func (e *editor) setMail(c MailChange) error {
	if !c.Enabled {
		c = MailChange{}
	}
	number := func(port int) string {
		if port == 0 {
			return ""
		}
		return strconv.Itoa(port)
	}
	was := e.means.rest.Alert
	for _, s := range []struct {
		name, was, now string
		means          func(*meaning)
	}{
		{"mail_to", was.MailTo, c.To, func(m *meaning) { m.rest.Alert.MailTo = c.To }},
		{"mail_from", was.MailFrom, c.From, func(m *meaning) { m.rest.Alert.MailFrom = c.From }},
		{"smtp_host", was.SMTPHost, c.Host, func(m *meaning) { m.rest.Alert.SMTPHost = c.Host }},
		{"smtp_port", number(was.SMTPPort), number(c.Port), func(m *meaning) { m.rest.Alert.SMTPPort = c.Port }},
		{"smtp_user", was.SMTPUser, c.User, func(m *meaning) { m.rest.Alert.SMTPUser = c.User }},
	} {
		if s.was == s.now {
			continue
		}
		if err := e.setUnder("alert", "", s.name, s.now, s.means); err != nil {
			return err
		}
	}
	return nil
}

// setRetention changes what is different, and no more, so that what was left out is still the
// default. Parse refuses days that cannot be used.
func (e *editor) setRetention(c RetentionChange) error {
	const about = "# Keep every backup for this long, and one a month for so many months after that.\n"
	if c.KeepMonthly < 0 { // which quote would not write as a number
		return errors.New("retention.keep_monthly: must not be negative")
	}
	was := e.means.rest.Retention
	if is, err := parseDuration(was.KeepAll, defaultKeepAll); err != nil || is%day != 0 || int(is/day) != c.KeepAllDays {
		days := fmt.Sprintf("%dd", c.KeepAllDays)
		if err := e.setUnder("retention", about, "keep_all", days, func(m *meaning) { m.rest.Retention.KeepAll = days }); err != nil {
			return err
		}
	}
	months := defaultKeepMonthly
	if was.KeepMonthly != nil {
		months = *was.KeepMonthly
	}
	if months == c.KeepMonthly {
		return nil
	}
	return e.setUnder("retention", about, "keep_monthly", strconv.Itoa(c.KeepMonthly), func(m *meaning) { m.rest.Retention.KeepMonthly = &c.KeepMonthly })
}

// setUnder changes one setting under section, which is alert or retention, or removes it if the
// value is "". about is the comment for a section that is not there yet.
func (e *editor) setUnder(section, about, name, value string, means func(*meaning)) error {
	in, ok := find(e.root, section, e.limit)
	text := name + ": " + quote(value)
	switch {
	case !ok:
		return e.addSetting(section+": {"+text+"}", about+section+":\n  "+text+"\n", means)
	case isNothing(in.value):
		at := e.offset(in.value)
		return e.step(in.key.Line, at, at, " {"+text+"}", means)
	case in.value.Kind != yaml.MappingNode:
		return &ByHandError{in.key.Line}
	}
	old, has := find(in.value, name, in.next)
	switch {
	case has && value == "":
		return e.removeEntry(in.value, old, means)
	case has:
		return e.setScalar(old, value, means)
	case len(in.value.Content) == 0:
		return e.addToFlow(in.value, text, means)
	}
	last, _ := find(in.value, in.value.Content[len(in.value.Content)-2].Value, in.next)
	return e.addEntry(in.value, last, text, means)
}

// removeEntry removes a setting from a mapping. Comments above it and below it stay.
func (e *editor) removeEntry(from *yaml.Node, old entry, means func(*meaning)) error {
	if isFlow(from) {
		for i := 0; i < len(from.Content); i += 2 {
			if from.Content[i] == old.key {
				return e.removeFromFlow(from, i/2, means)
			}
		}
	}
	line := old.key.Line
	return e.step(line, e.start(line), e.start(e.afterAlone(line, old.next)), "", means)
}

// isSize tells whether what is written means this many gigabytes.
func isSize(written string, def int64, want int) bool {
	is, err := parseSize(written, def, 0)
	return err == nil && is == int64(want)*gigabyte
}

// addSetting adds a setting at the end. short is without a comment, for where there is no
// room for one.
func (e *editor) addSetting(short, long string, means func(*meaning)) error {
	if isFlow(e.root) {
		return e.addToFlow(e.root, short, means)
	}
	var lines strings.Builder
	if !isEmpty(e.line(e.limit - 1)) {
		lines.WriteString("\n")
	}
	for line := range strings.Lines(long) {
		lines.WriteString(strings.Repeat(" ", e.root.Column-1) + line)
	}
	at, text := e.linesBefore(e.limit, lines.String())
	return e.step(e.limit-1, at, at, text, means)
}

// setScalar changes a value that is not a list, and keeps its quotes.
func (e *editor) setScalar(old entry, value string, means func(*meaning)) error {
	line, at := old.key.Line, e.offset(old.value)
	if isNothing(old.value) {
		return e.step(line, at, at, " "+quote(value), means)
	}
	end, ok := e.scalarEnd(old.value)
	if !ok {
		return &ByHandError{line}
	}
	switch old.value.Style {
	case yaml.DoubleQuotedStyle:
		value = doubleQuoted(value)
	case yaml.SingleQuotedStyle:
		value = singleQuoted(value)
	default:
		value = quote(value)
	}
	return e.step(line, at, end, value, means)
}

// isNothing tells whether nothing is written where a value could be.
func isNothing(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.Tag == "!!null" && n.Value == "" && n.Anchor == ""
}

// scalarEnd returns the end of a value that is in one piece. One with an anchor, a tag or
// lines of its own is not.
func (e *editor) scalarEnd(n *yaml.Node) (int, bool) {
	at := e.offset(n)
	rest := e.text[at:]
	switch {
	case n.Kind != yaml.ScalarNode || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0:
		return 0, false
	case n.Style == 0:
		return at + len(n.Value), n.Value != "" && bytes.HasPrefix(rest, []byte(n.Value))
	case len(rest) > 0 && (rest[0] == '"' || rest[0] == '\''):
		end := quotedEnd(rest)
		return at + end, end > 0
	}
	return 0, false
}

// quotedEnd returns the length of the text in quotes that b begins with, or 0.
func quotedEnd(b []byte) int {
	for i := 1; i < len(b); i++ {
		switch {
		case b[0] == '"' && b[i] == '\\':
			i++
		case b[0] == '\'' && b[i] == '\'' && i+1 < len(b) && b[i+1] == '\'':
			i++
		case b[i] == b[0]:
			return i + 1
		}
	}
	return 0
}

// rules returns the exclude rules of a folder, or those for all if it is "".
func (e *editor) rules(path string) (now []string, in *yaml.Node, next int, set func(*meaning, []string), err error) {
	if path == "" {
		return e.means.Exclude, e.root, e.limit, func(m *meaning, rules []string) { m.Exclude = rules }, nil
	}
	f, err := e.folder(path)
	if err == nil {
		err = f.mapping()
	}
	if err != nil {
		return nil, nil, 0, nil, err
	}
	return e.means.Folders[f.index].Exclude, f.node, f.next, func(m *meaning, rules []string) { m.Folders[f.index].Exclude = rules }, nil
}

func (e *editor) changeRules(path string, change Rules) error {
	for _, rule := range change.Remove {
		for { // it may be there twice
			now, in, next, set, err := e.rules(path)
			if err != nil {
				return err
			}
			i := slices.Index(now, rule)
			if i < 0 {
				break
			}
			list, ok := find(in, "exclude", next)
			if !ok { // it is from another place
				return &ByHandError{in.Line}
			}
			if err := e.removeItem(list, i, len(now), func(m *meaning) { set(m, slices.Delete(slices.Clone(now), i, i+1)) }); err != nil {
				return err
			}
		}
	}
	for _, rule := range change.Add {
		now, in, next, set, err := e.rules(path)
		if err != nil {
			return err
		}
		if slices.Contains(now, rule) {
			continue
		}
		means := func(m *meaning) { set(m, append(slices.Clone(now), rule)) }
		list, ok := find(in, "exclude", next)
		item := singleQuoted(rule)
		switch {
		case ok:
			err = e.addItem(list, in, item, ownRules, means)
		case path == "":
			err = e.addSetting("exclude: ["+item+"]", "# What to leave out in every folder.\nexclude:\n  - "+item+"\n", means)
		case isFlow(in):
			err = e.addToFlow(in, "exclude: ["+item+"]", means)
		default:
			last := entry{in.Content[len(in.Content)-2], in.Content[len(in.Content)-1], next}
			err = e.addEntry(in, last, "exclude:\n  - "+item, means)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ownRules is above the rules that are added to a list with comments, or they would seem to
// be what the last comment tells.
const ownRules = "# Added in the app."

// isList tells whether the value of a setting is a list that can be changed here.
func isList(n *yaml.Node, items int) bool {
	return n.Kind == yaml.SequenceNode && len(n.Content) == items
}

func (e *editor) removeItem(list entry, i, of int, means func(*meaning)) error {
	if !isList(list.value, of) {
		return &ByHandError{list.key.Line}
	}
	item := list.value.Content[i]
	if isFlow(list.value) {
		return e.removeFromFlow(list.value, i, means)
	}
	begin, ok := e.dashLine(item)
	next := list.next
	if ok && i+1 < of {
		next, ok = e.dashLine(list.value.Content[i+1])
	}
	if !ok || next <= begin {
		return &ByHandError{item.Line}
	}
	if item.Kind == yaml.MappingNode { // what is further in may be a setting that is turned off
		return e.step(item.Line, e.start(begin), e.start(e.after(begin, next, indentOf(e.line(begin)))), "", means)
	}
	end := e.afterAlone(begin, next)
	if strings.TrimSpace(e.line(begin-1)) == ownRules && (i+1 == of || !isDash(e.line(end))) {
		begin-- // as nothing is left below the heading
	}
	return e.step(item.Line, e.start(begin), e.start(end), "", means)
}

// addItem adds an item at the end of the list, which is a setting in the mapping in. A heading
// is put above it if the items before it have one.
func (e *editor) addItem(list entry, in *yaml.Node, item, heading string, means func(*meaning)) error {
	line := list.key.Line
	switch {
	case isNothing(list.value) && !isFlow(in):
		at, text := e.linesBefore(line+1, strings.Repeat(" ", in.Column+1)+"- "+item+"\n")
		return e.step(line, at, at, text, means)
	case isNothing(list.value):
		at := e.offset(list.value)
		return e.step(line, at, at, " ["+item+"]", means)
	case list.value.Kind == yaml.ScalarNode && list.value.Tag == "!!null":
		end, ok := e.scalarEnd(list.value)
		if !ok {
			return &ByHandError{line}
		}
		return e.step(line, e.offset(list.value), end, "["+item+"]", means)
	case list.value.Kind != yaml.SequenceNode:
		return &ByHandError{line}
	case isFlow(list.value):
		return e.addToFlow(list.value, item, means)
	}
	last := list.value.Content[len(list.value.Content)-1]
	begin, ok := e.dashLine(last)
	if !ok {
		return &ByHandError{last.Line}
	}
	indent := indentOf(e.line(begin))
	text := indent + "- " + item + "\n"
	end := e.after(begin, list.next, indent)
	if heading != "" {
		// Comments at the end of the list are about what was there. Without an indent, they may
		// be about what comes next.
		for indent != "" && end < list.next && isComment(e.line(end)) && indentOf(e.line(end)) == indent {
			end++
		}
		n := end - 1
		for n > line && !isComment(e.line(n)) {
			n--
		}
		if n > line && strings.TrimSpace(e.line(n)) != heading {
			text = indent + heading + "\n" + text
		}
	}
	at, text := e.linesBefore(end, text)
	return e.step(last.Line, at, at, text, means)
}

func (e *editor) addFolder(f NewFolder) error {
	means := func(m *meaning) { m.Folders = append(m.Folders, f) }
	list, ok := find(e.root, "folders", e.limit)
	if !ok {
		return &ByHandError{e.root.Line}
	}
	parts := []string{"path: " + quote(f.Path)}
	if f.Every != "" {
		parts = append(parts, "every: "+quote(f.Every))
	}
	if list.value.Kind != yaml.SequenceNode || isFlow(list.value) {
		if len(f.Exclude) > 0 {
			rules := make([]string, len(f.Exclude))
			for i, rule := range f.Exclude {
				rules[i] = singleQuoted(rule)
			}
			parts = append(parts, "exclude: ["+strings.Join(rules, ", ")+"]")
		}
		return e.addItem(list, e.root, "{"+strings.Join(parts, ", ")+"}", "", means)
	}
	// The settings stand below each other as in the folder before it.
	gap := 1
	last := list.value.Content[len(list.value.Content)-1]
	if begin, ok := e.dashLine(last); ok && begin == last.Line && last.Kind == yaml.MappingNode && !isFlow(last) {
		gap = max(1, last.Column-len(indentOf(e.line(begin)))-2)
	}
	indent := ""
	if begin, ok := e.dashLine(last); ok {
		indent = indentOf(e.line(begin))
	}
	indent += strings.Repeat(" ", gap+1)
	if len(f.Exclude) > 0 {
		parts = append(parts, "exclude:")
		for _, rule := range f.Exclude {
			parts = append(parts, "  - "+singleQuoted(rule))
		}
	}
	return e.addItem(list, e.root, strings.Repeat(" ", gap-1)+strings.Join(parts, "\n"+indent), "", means)
}

func (e *editor) removeFolder(path string) error {
	f, err := e.folder(path)
	if err != nil {
		return err
	}
	return e.removeItem(f.list, f.index, len(e.means.Folders), func(m *meaning) { m.Folders = slices.Delete(m.Folders, f.index, f.index+1) })
}

// flow is a list or a mapping in brackets.
type flow struct {
	items  [][2]int // where each begins and ends
	commas []int    // the one after each, as far as there are any
	open   int
}

// flowOf finds the items of n.
func (e *editor) flowOf(n *yaml.Node) (flow, bool) {
	f := flow{open: e.offset(n)}
	if f.open >= len(e.text) || e.text[f.open] != '[' && e.text[f.open] != '{' {
		return f, false // it has an anchor or a tag
	}
	want := len(n.Content)
	if n.Kind == yaml.MappingNode {
		want /= 2
	}
	from, to, depth := -1, 0, 1
	plain, space := false, true
	for i := f.open + 1; i < len(e.text); i++ {
		c := e.text[i]
		size := 1
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			space = true
			continue
		case c == '#' && space:
			for i+1 < len(e.text) && e.text[i+1] != '\n' {
				i++
			}
			continue
		case !plain && (c == '"' || c == '\''):
			if size = quotedEnd(e.text[i:]); size == 0 {
				return f, false
			}
		case c == '[' || c == '{':
			depth++
			plain = false
		case c == ']' || c == '}':
			depth--
			plain = false
			if depth == 0 {
				if from >= 0 {
					f.items = append(f.items, [2]int{from, to})
				}
				return f, len(f.items) == want
			}
		case c == ',':
			plain = false
			if depth == 1 {
				if from < 0 {
					return f, false
				}
				f.items, f.commas = append(f.items, [2]int{from, to}), append(f.commas, i)
				from, space = -1, false
				continue
			}
		case c == ':' && (!plain || i+1 == len(e.text) || strings.IndexByte(" \t\r\n,[]{}", e.text[i+1]) >= 0):
			plain = false
		default:
			plain = true
		}
		if from < 0 {
			from = i
		}
		to, space = i+size, false
		i += size - 1
	}
	return f, false
}

func (e *editor) addToFlow(n *yaml.Node, item string, means func(*meaning)) error {
	f, ok := e.flowOf(n)
	if !ok {
		return &ByHandError{n.Line}
	}
	if len(f.items) == 0 {
		return e.step(n.Line, f.open+1, f.open+1, item, means)
	}
	at := f.items[len(f.items)-1][1]
	return e.step(n.Line, at, at, ", "+item, means)
}

func (e *editor) removeFromFlow(n *yaml.Node, i int, means func(*meaning)) error {
	f, ok := e.flowOf(n)
	if !ok {
		return &ByHandError{n.Line}
	}
	from, to := f.items[i][0], f.items[i][1]
	hasComma := i < len(f.commas)
	if hasComma {
		to = f.commas[i] + 1
	}
	// If it has lines of its own, they go.
	begin := bytes.LastIndexByte(e.text[:from], '\n') + 1
	end := len(e.text)
	if n := bytes.IndexByte(e.text[to:], '\n'); n >= 0 {
		end = to + n + 1
	}
	rest := strings.TrimRight(string(e.text[to:end]), "\r\n")
	switch {
	case isEmpty(string(e.text[begin:from])) && (isEmpty(rest) || isComment(rest)):
		from, to = begin, end
	case hasComma:
		for to < len(e.text) && (e.text[to] == ' ' || e.text[to] == '\t') {
			to++
		}
	case i > 0 && isEmpty(string(e.text[f.commas[i-1]+1:from])):
		from = f.commas[i-1]
	}
	return e.step(n.Content[min(i, len(n.Content)-1)].Line, from, to, "", means)
}

// quote writes a value so that YAML reads it as it is, without quotes where that is sure. A
// bare ~ is the home folder.
func quote(s string) string {
	if s == "~" {
		return s
	}
	plain := s != "" && !strings.HasSuffix(s, " ") && (s[0] == '/' || s[0] == '~' || s[0] >= '0' && s[0] <= '9' || s == "true" || s == "false")
	for _, r := range s {
		plain = plain && (r == ' ' || r == '/' || r == '~' || r == '.' || r == '-' || r == '_' || r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)))
	}
	if plain {
		return s
	}
	return singleQuoted(s)
}

// singleQuoted uses other quotes where these cannot hold s.
func singleQuoted(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return doubleQuoted(s)
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func doubleQuoted(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteRune('\\')
			b.WriteRune(r)
		case unicode.IsPrint(r):
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, `\U%08X`, r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
