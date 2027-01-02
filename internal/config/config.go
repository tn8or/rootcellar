// SPDX-License-Identifier: MPL-2.0

// Package config reads and validates the YAML configuration file.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/mail"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/tn8or/rootcellar/internal/restic"
)

// Config is a validated configuration.
type Config struct {
	Target  Target
	Exclude []string // applies to every folder
	// CloudFiles is whether files that are only in the cloud are fetched and backed up.
	// It is left out when false, so that it does not change older fingerprints.
	CloudFiles bool `json:",omitempty"`
	// CloudKeepFree is how many bytes must stay free on this computer when they are fetched in
	// portions. It is zero if CloudFiles is not set.
	CloudKeepFree int64 `json:",omitempty"`
	Threads       int   `json:",omitempty"` // how much this computer does at a time
	// Connections is the most connections to a server at a time.
	Connections int `json:",omitempty"`
	// KeepAwake is whether the computer is kept from going to sleep by itself while a
	// backup runs on mains power.
	KeepAwake bool `json:",omitempty"`
	// OnBattery is whether backups are also made by themselves while the computer runs on its
	// battery.
	OnBattery bool `json:",omitempty"`
	// History is how many backups of each folder are remembered; 0 for none.
	History int `json:",omitempty"`
	// Photos is set if the Photos library of this Mac is backed up.
	Photos    *Photos `json:",omitempty"`
	Retention Retention
	Folders   []Folder
	Alert     Alert
}

// Target is where the backups go: a local or network path, a server with SFTP, or a bucket in
// an S3-compatible storage.
type Target struct {
	User, Host string // User is only for a server
	Port       int
	Path       string // on a server, relative to the login folder unless it starts with "/"; in a bucket, "" for all of it
	// Bucket and Plain are left out when empty, so that they do not change older fingerprints.
	Bucket string `json:",omitempty"`
	Plain  bool   `json:",omitempty"` // the storage is asked over http, and not https
}

// IsLocal tells whether t is a path, which can also be on the network.
func (t Target) IsLocal() bool { return t.Host == "" }

// IsServer tells whether t is on a server with SFTP.
func (t Target) IsServer() bool { return t.Host != "" && t.Bucket == "" }

// IsBucket tells whether t is in a bucket.
func (t Target) IsBucket() bool { return t.Bucket != "" }

// BucketURL returns t, which is in a bucket, as it is written in the configuration. restic
// takes the same text.
func (t Target) BucketURL() string { return bucketPrefix + t.StorageURL("/"+t.Bucket+"/"+t.Path) }

// StorageURL returns the address of path at the storage that has the bucket.
func (t Target) StorageURL(path string) string {
	u := url.URL{Scheme: "https", Host: t.Host, Path: strings.TrimSuffix(path, "/")}
	usual := defaultTLSPort
	if t.Plain {
		u.Scheme, usual = "http", defaultPlainPort
	}
	if t.Port != usual || strings.Contains(t.Host, ":") {
		u.Host = net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	}
	return u.String()
}

// Retention says how long snapshots are kept.
type Retention struct {
	KeepAllDays, KeepMonthly int
}

// Folder is one folder to back up.
type Folder struct {
	Path    string
	Every   time.Duration
	Exclude []string // applies to this folder only
}

// Photos says how the Photos library of a Mac is backed up.
type Photos struct {
	Every time.Duration
	// Portion is how many bytes are fetched from iCloud before they are backed up.
	Portion int64
	// KeepFree is how many bytes must be free on this computer for more to be fetched.
	KeepFree int64
}

// Alert says when to send mail and how.
type Alert struct {
	NoSuccessFor               time.Duration
	MailTo, MailFrom, SMTPHost string
	SMTPUser                   string
	SMTPPort                   int
}

const (
	day = 24 * time.Hour

	defaultKeepAll      = 90 * day
	defaultKeepMonthly  = 12
	defaultEvery        = day
	defaultNoSuccessFor = 3 * day
	defaultSFTPPort     = 22
	defaultTLSPort      = 443
	defaultPlainPort    = 80
	defaultThreads      = 4
	defaultConnections  = 4
	defaultHistory      = 100 // about 16 days if a folder is backed up every 4 hours

	gigabyte        = 1_000_000_000
	defaultPortion  = 10 * gigabyte
	defaultKeepFree = 10 * gigabyte // with 20, macOS removed nothing that Photos had fetched
	leastKeepFree   = 5 * gigabyte  // macOS gets into trouble with less
)

// DefaultCloudKeepFree is CloudKeepFree unless the configuration says something else.
const DefaultCloudKeepFree = defaultKeepFree

// PhotosSizes are sizes for the backup of the Photos library, in whole gigabytes.
type PhotosSizes struct{ Portion, KeepFree, LeastKeepFree int }

// PhotosSizesIn returns those that are written in b, also if the library is not backed up, or
// the defaults. b must be a valid configuration.
func PhotosSizesIn(b []byte) (PhotosSizes, error) {
	f, err := decode(b)
	if err != nil {
		return PhotosSizes{}, err
	}
	on := true
	p := &photos{}
	if f.Photos != nil {
		*p = *f.Photos
	}
	p.Enabled = &on
	parsed, err := parsePhotos(p)
	if err != nil {
		return PhotosSizes{}, fmt.Errorf("photos.%w", err)
	}
	return PhotosSizes{int(parsed.Portion / gigabyte), int(parsed.KeepFree / gigabyte), leastKeepFree / gigabyte}, nil
}

// file is the layout of the YAML file, before validation.
type file struct {
	Target      string   `yaml:"target"`
	Exclude     []string `yaml:"exclude,omitempty"`
	CloudFiles  bool     `yaml:"cloud_files,omitempty"`
	CloudFree   string   `yaml:"cloud_keep_free,omitempty"`
	Threads     *int     `yaml:"threads,omitempty"`
	Connections *int     `yaml:"connections,omitempty"`
	KeepAwake   *bool    `yaml:"keep_awake,omitempty"`
	OnBattery   *bool    `yaml:"on_battery,omitempty"`
	History     *int     `yaml:"history,omitempty"`
	Photos      *photos  `yaml:"photos,omitempty"`
	Retention   struct {
		KeepAll     string `yaml:"keep_all,omitempty"`
		KeepMonthly *int   `yaml:"keep_monthly,omitempty"`
	} `yaml:"retention,omitempty"`
	Folders []folder `yaml:"folders"`
	Alert   struct {
		NoSuccessFor string `yaml:"no_success_for,omitempty"`
		MailTo       string `yaml:"mail_to,omitempty"`
		MailFrom     string `yaml:"mail_from,omitempty"`
		SMTPHost     string `yaml:"smtp_host,omitempty"`
		SMTPPort     int    `yaml:"smtp_port,omitempty"`
		SMTPUser     string `yaml:"smtp_user,omitempty"`
	} `yaml:"alert,omitempty"`
}

type photos struct {
	Enabled  *bool  `yaml:"enabled"`
	Every    string `yaml:"every,omitempty"`
	Portion  string `yaml:"portion,omitempty"`
	KeepFree string `yaml:"keep_free,omitempty"`
}

type folder struct {
	Path    yaml.Node `yaml:"path"`
	Every   string    `yaml:"every,omitempty"`
	Exclude []string  `yaml:"exclude,omitempty"`
}

// Load reads the configuration file at path, and refuses a target that overlaps with
// a folder. home is what ~ means, as for Parse.
func Load(path, home string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b, home)
	if err == nil {
		err = c.CheckOverlap()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse validates the configuration in b. A leading "~/" in a path means home, and
// so does "~" as the path of a folder.
func Parse(b []byte, home string) (*Config, error) {
	f, err := decode(b)
	if err != nil {
		return nil, err
	}

	c := &Config{
		Exclude:    expandAll(f.Exclude, home),
		CloudFiles: f.CloudFiles,
		KeepAwake:  f.KeepAwake == nil || *f.KeepAwake,
		OnBattery:  f.onBattery(),
		Alert: Alert{
			MailTo:   f.Alert.MailTo,
			MailFrom: f.Alert.MailFrom,
			SMTPHost: f.Alert.SMTPHost,
			SMTPPort: f.Alert.SMTPPort,
			SMTPUser: f.Alert.SMTPUser,
		},
	}
	if c.Target, err = parseTarget(f.Target, home); err != nil {
		return nil, fmt.Errorf("target: %w", err)
	}

	keepAll, err := parseDuration(f.Retention.KeepAll, defaultKeepAll)
	if err != nil {
		return nil, fmt.Errorf("retention.keep_all: %w", err)
	}
	if keepAll%day != 0 {
		return nil, errors.New("retention.keep_all: must be whole days, such as 90d")
	}
	if err := checkExclude(c.Exclude); err != nil {
		return nil, fmt.Errorf("exclude: %w", err)
	}
	c.Retention = Retention{KeepAllDays: int(keepAll / day), KeepMonthly: defaultKeepMonthly}
	if n := f.Retention.KeepMonthly; n != nil {
		if *n < 0 {
			return nil, errors.New("retention.keep_monthly: must not be negative")
		}
		c.Retention.KeepMonthly = *n
	}

	c.Threads = defaultThreads
	if n := f.Threads; n != nil {
		if *n < 1 {
			return nil, errors.New("threads: must be at least 1")
		}
		c.Threads = *n
	}
	c.Connections = defaultConnections
	if n := f.Connections; n != nil {
		if *n < 1 { // only the server knows what is too many
			return nil, errors.New("connections: must be at least 1")
		}
		c.Connections = *n
	}

	c.History = defaultHistory
	if n := f.History; n != nil {
		if *n < 0 {
			return nil, errors.New("history: must not be negative")
		}
		c.History = *n
	}

	// Also where it is not used, so that a mistake is found at once.
	keepFree, err := parseSize(f.CloudFree, defaultKeepFree, leastKeepFree)
	if err != nil {
		return nil, fmt.Errorf("cloud_keep_free: %w", err)
	}
	if c.CloudFiles {
		c.CloudKeepFree = keepFree
	}

	if c.Photos, err = parsePhotos(f.Photos); err != nil {
		return nil, fmt.Errorf("photos.%w", err)
	}

	if len(f.Folders) == 0 {
		return nil, errors.New("folders: at least one folder is needed")
	}
	seen := make(map[string]bool)
	for i, in := range f.Folders {
		given, err := folderPath(in.Path)
		if err != nil {
			return nil, fmt.Errorf("folders[%d].path: %w", i, err)
		}
		path := ExpandHome(given, home)
		if given == "~" {
			path = home
		}
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("folders[%d].path: %q is not an absolute path", i, given)
		}
		path = filepath.Clean(path)
		if seen[path] {
			return nil, fmt.Errorf("folders[%d].path: %q is listed twice", i, given)
		}
		seen[path] = true

		every, err := parseDuration(in.Every, defaultEvery)
		if err != nil {
			return nil, fmt.Errorf("folders[%d].every: %w", i, err)
		}
		exclude := expandAll(in.Exclude, home)
		if err := checkExclude(exclude); err != nil {
			return nil, fmt.Errorf("folders[%d].exclude: %w", i, err)
		}
		c.Folders = append(c.Folders, Folder{Path: path, Every: every, Exclude: exclude})
	}

	if c.Alert.NoSuccessFor, err = parseDuration(f.Alert.NoSuccessFor, defaultNoSuccessFor); err != nil {
		return nil, fmt.Errorf("alert.no_success_for: %w", err)
	}
	for name, address := range map[string]string{"mail_to": c.Alert.MailTo, "mail_from": c.Alert.MailFrom} {
		if _, err := mail.ParseAddress(address); address != "" && err != nil {
			return nil, fmt.Errorf("alert.%s: %q is not a mail address", name, address)
		}
	}
	// One without the other looks as if there will be mail, but there will not.
	if c.Alert.MailTo != "" && c.Alert.SMTPHost == "" {
		return nil, errors.New("alert.smtp_host: missing, as no mail can be sent to alert.mail_to without a mail server")
	}
	if c.Alert.SMTPHost != "" && c.Alert.MailTo == "" {
		return nil, errors.New("alert.mail_to: missing, as nobody gets the mail that alert.smtp_host is for")
	}
	if c.Alert.SMTPPort < 0 || c.Alert.SMTPPort > math.MaxUint16 {
		return nil, errors.New("alert.smtp_port: not a port number")
	}
	return c, nil
}

// onBattery is true if it is not written.
func (f *file) onBattery() bool { return f.OnBattery == nil || *f.OnBattery }

func decode(b []byte) (file, error) {
	var f file
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	// An empty file gives io.EOF, and is then reported as a missing target.
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return file{}, explain(err)
	}
	return f, nil
}

var unknownSetting = regexp.MustCompile(`^(line \d+: )field (.*) not found in type (?s:.*)$`)

// explain writes what is wrong with the YAML for someone who does not know our types.
func explain(err error) error {
	var wrong *yaml.TypeError
	if !errors.As(err, &wrong) {
		return err
	}
	var lines, misplaced []string
	for _, line := range wrong.Errors {
		if m := unknownSetting.FindStringSubmatch(line); m != nil && isTopSetting(m[2]) {
			misplaced = append(misplaced, fmt.Sprintf(`%s"%s" is in the wrong place. It is a setting of its own, like folders, so write it at the very start of a line, without spaces or "-" before it`, m[1], m[2]))
		}
		lines = append(lines, unknownSetting.ReplaceAllString(line, `${1}unknown setting "${2}", misspelled or from a newer version of Rootcellar`))
	}
	if len(misplaced) > 0 {
		lines = misplaced // the others may only be what belongs to it
	}
	return errors.New(strings.Join(lines, "\n"))
}

// isTopSetting tells whether the configuration has a setting with this name that is not
// inside another one.
func isTopSetting(name string) bool {
	for f := range reflect.TypeFor[file]().Fields() {
		if tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ","); tag == name {
			return true
		}
	}
	return false
}

// Fingerprint returns a hash that differs between configurations that mean something
// else, but not when only the text of the file does.
func (c *Config) Fingerprint() string {
	same := *c
	if same.Threads == defaultThreads {
		same.Threads = 0 // left out, as in fingerprints from before there was such a setting
	}
	if same.Connections == defaultConnections {
		same.Connections = 0
	}
	if same.CloudKeepFree == DefaultCloudKeepFree {
		same.CloudKeepFree = 0
	}
	switch same.History {
	case defaultHistory:
		same.History = 0
	case 0:
		same.History = -1
	}
	// The same goes for these, which are only in the fingerprint when they are off.
	same.KeepAwake, same.OnBattery = !c.KeepAwake, !c.OnBattery
	b, err := json.Marshal(same)
	if err != nil {
		panic(err) // it has only text and numbers
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CheckRule refuses an exclude rule as Parse does.
func CheckRule(rule string) error { return checkExclude([]string{rule}) }

// checkExclude refuses the rules that restic would refuse, or read as exceptions to
// others.
func checkExclude(rules []string) error {
	for _, rule := range rules {
		if strings.HasPrefix(rule, "!") {
			return fmt.Errorf(`%q must not start with "!"; write "[!]" to match a name that does`, rule)
		}
		if err := restic.CheckPattern(rule); err != nil {
			return err
		}
	}
	return nil
}

// ExcludesFor returns the global rules followed by those of f, without duplicates.
func (c *Config) ExcludesFor(f Folder) []string {
	var all []string
	for _, rule := range slices.Concat(c.Exclude, f.Exclude) {
		if !slices.Contains(all, rule) {
			all = append(all, rule)
		}
	}
	return all
}

// parseTarget reads an sftp:// URL, an s3: address or an absolute local or network path.
// Its errors never repeat the value, which may hold a password.
func parseTarget(s, home string) (Target, error) {
	if s == "" {
		return Target{}, errors.New("missing")
	}
	if isBucket(s) {
		return parseBucket(s)
	}
	if !isURL(s) {
		path := ExpandHome(s, home)
		// A UNC path is only absolute on Windows. Elsewhere it names a local
		// file, so it must not pass.
		if !filepath.IsAbs(path) {
			return Target{}, errors.New("must be an sftp:// URL, an s3:https:// address or an absolute path")
		}
		return Target{Path: path}, nil
	}

	u, err := url.Parse(s)
	if err != nil || u.Scheme != "sftp" {
		return Target{}, errors.New("not a valid sftp:// URL")
	}
	if _, ok := u.User.Password(); ok {
		return Target{}, errors.New("must not contain a password, as login is by SSH key")
	}
	if strings.ContainsAny(s, "?#") {
		return Target{}, errors.New("write ? as %3F and # as %23")
	}
	t := Target{
		User: u.User.Username(),
		Host: u.Hostname(),
		Port: defaultSFTPPort,
		// The first "/" only separates the path from the host.
		Path: strings.TrimPrefix(u.Path, "/"),
	}
	if t.User == "" || t.Host == "" || t.Path == "" {
		return Target{}, errors.New("needs a user, a host and a path: sftp://user@host/path")
	}
	// The user and host become arguments of a program.
	if !safeForSSHConfig(t.User) || !safeForSSHConfig(t.Host) {
		return Target{}, errors.New(`user and host must not hold spaces, quotes or control characters, or start with "-"`)
	}
	if strings.ContainsFunc(t.Path, unicode.IsControl) {
		return Target{}, errors.New("path must not hold control characters")
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return Target{}, errors.New("not a port number")
		}
		t.Port = int(n)
	}
	return t, nil
}

// bucketPrefix starts an address of a bucket, as it does for restic.
const bucketPrefix = "s3:"

func isBucket(target string) bool { return strings.HasPrefix(target, bucketPrefix) }

// parseBucket reads s3:https://host/bucket/path.
func parseBucket(s string) (Target, error) {
	wrong := errors.New("needs the address of the storage and a bucket: s3:https://host/bucket/path")
	u, err := url.Parse(strings.TrimPrefix(s, bucketPrefix))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" {
		return Target{}, wrong
	}
	if u.User != nil {
		return Target{}, errors.New("must not contain the access key, which setup asks for")
	}
	if strings.ContainsAny(s, "?#") {
		return Target{}, errors.New("write ? as %3F and # as %23")
	}
	t := Target{Host: u.Hostname(), Port: defaultTLSPort, Plain: u.Scheme == "http"}
	if t.Plain {
		t.Port = defaultPlainPort
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return Target{}, errors.New("not a port number")
		}
		t.Port = int(n)
	}
	t.Bucket, t.Path, _ = strings.Cut(strings.Trim(u.Path, "/"), "/")
	if t.Bucket == "" {
		return Target{}, wrong
	}
	// Names in a bucket are only texts, so restic cleans the path. What we show must be that.
	if whole := t.Bucket + "/" + t.Path; path.Clean("/"+whole) != "/"+strings.TrimSuffix(whole, "/") {
		return Target{}, errors.New(`the path must not hold "." or "..", or two slashes together`)
	}
	if strings.ContainsFunc(t.Bucket+t.Path, unicode.IsControl) {
		return Target{}, errors.New("path must not hold control characters")
	}
	return t, nil
}

// isURL tells whether a target is a URL, and not a path.
func isURL(target string) bool { return strings.Contains(target, "://") }

func safeForSSHConfig(s string) bool {
	return !strings.HasPrefix(s, "-") && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r) || r == '"' || r == '\''
	})
}

// parseDuration reads Go syntax or whole days ("90d"). Empty gives def.
func parseDuration(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	var d time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.ParseInt(days, 10, 64)
		if err != nil || n > int64(math.MaxInt64/day) {
			return 0, fmt.Errorf("%q is not a number of days", s)
		}
		// Checked before multiplying, as a large negative count wraps around.
		if n <= 0 {
			return 0, fmt.Errorf("%q must be more than zero", s)
		}
		d = time.Duration(n) * day
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("%q is not a duration, such as 4h or 3d", s)
		}
	}
	if d <= 0 {
		return 0, fmt.Errorf("%q must be more than zero", s)
	}
	return d, nil
}

// parsePhotos returns nil if the Photos library is not backed up.
func parsePhotos(in *photos) (*Photos, error) {
	if in == nil {
		return nil, nil
	}
	if in.Enabled == nil {
		return nil, errors.New("enabled: missing; write true to back up the Photos library, or false")
	}
	p := &Photos{}
	var err error
	if p.Every, err = parseDuration(in.Every, defaultEvery); err != nil {
		return nil, fmt.Errorf("every: %w", err)
	}
	if p.Portion, err = parseSize(in.Portion, defaultPortion, gigabyte); err != nil {
		return nil, fmt.Errorf("portion: %w", err)
	}
	if p.KeepFree, err = parseSize(in.KeepFree, defaultKeepFree, leastKeepFree); err != nil {
		return nil, fmt.Errorf("keep_free: %w", err)
	}
	if !*in.Enabled {
		return nil, nil
	}
	return p, nil
}

// parseSize reads whole gigabytes ("20GB"). Empty gives def.
func parseSize(s string, def, least int64) (int64, error) {
	if s == "" {
		return def, nil
	}
	digits, ok := strings.CutSuffix(strings.ToUpper(s), "GB")
	n, err := strconv.ParseInt(strings.TrimSpace(digits), 10, 32)
	if !ok || err != nil {
		return 0, fmt.Errorf("%q is not a size in whole gigabytes, such as 20GB", s)
	}
	if n*gigabyte < least {
		return 0, fmt.Errorf("must be at least %dGB", least/gigabyte)
	}
	return n * gigabyte, nil
}

// folderPath returns the path of a folder as it is written. A bare ~ is null in
// YAML, but here it is meant as the home folder.
func folderPath(n yaml.Node) (path string, err error) {
	if n.Kind == yaml.ScalarNode && n.Value == "~" {
		return "~", nil
	}
	if n.IsZero() {
		return "", nil
	}
	err = n.Decode(&path)
	return path, err
}

// ExpandHome replaces a leading "~/", or "~\" on Windows, with home. It leaves a
// bare "~", which is a file name in an exclude rule.
func ExpandHome(path, home string) string {
	if len(path) >= 2 && path[0] == '~' && os.IsPathSeparator(path[1]) {
		return filepath.Join(home, path[2:])
	}
	return path
}

func expandAll(paths []string, home string) []string {
	var out []string
	for _, p := range paths {
		out = append(out, ExpandHome(p, home))
	}
	return out
}
