// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// bucketKinds are what a storage with buckets says, as textKinds. The names of files are not in
// these messages.
var bucketKinds = []struct {
	kind  Kind
	texts []string
}{
	{KeyRejected, []string{"access denied", "unauthorized", "access key id you provided does not exist", "signature we calculated does not match"}},
	{NoBucket, []string{"specified bucket does not exist"}},
	{TargetFull, []string{"minimum free drive threshold", "insufficient storage"}},
	{Offline, []string{"connection closed by foreign host", "no such host", "i/o timeout", "handshake timeout", "deadline exceeded", "unexpected eof", "circuit breaker open"}},
}

func bucketKind(text string) Kind {
	text = strings.ToLower(text)
	for _, k := range bucketKinds {
		for _, t := range k.texts {
			if strings.Contains(text, t) {
				return k.kind
			}
		}
	}
	return Unknown
}

// askWhy returns err, from a run that failed, with a better Kind if the storage knows one.
func (r *Runner) askWhy(ctx context.Context, err error) error {
	var e *Error
	if r.Bucket == nil || ctx.Err() != nil || !errors.As(err, &e) || e.Kind != Unknown && e.Kind != Offline || e.ExitCode == 3 {
		return err
	}
	if why := (*Error)(nil); errors.As(r.Bucket.Ask(ctx), &why) {
		e.Kind, e.Message = why.Kind, why.Message+"\n"+e.Message
	} else if e.Kind == Unknown {
		first, _, _ := strings.Cut(e.Message, "\n")
		e.Kind = bucketKind(first)
	}
	return r.hideSecret(e)
}

// hideSecret removes the secret of the bucket from the message of err.
func (r *Runner) hideSecret(err error) error {
	var e *Error
	if r.Bucket != nil && r.Bucket.Secret != "" && errors.As(err, &e) {
		e.Message = strings.ReplaceAll(e.Message, r.Bucket.Secret, "***")
	}
	return err
}

// refusedByRule is what restic says when it tries again to remove or write a file that a rule of
// the storage protects, such as "Remove(<data/0123456789>) returned error, retrying after 1s:
// client.RemoveObject: The object is locked by the bucket policy." The storages have their own
// words for it.
var refusedByRule = regexp.MustCompile(`^(Remove|Save)\(<([a-z]+)/[^>]*>\) returned error, retrying after [^:]*: client\.(?:RemoveObject|PutObject): (.*(?i:\block|retention|\bworm\b|immutab).*)$`)

// ruleWatcher reads the errors of restic, and calls refused when a rule of the storage is in the
// way. Otherwise, restic tries for 15 minutes with each file.
type ruleWatcher struct {
	refused func(*Error)
	partial []byte
}

func (w *ruleWatcher) Write(p []byte) (int, error) {
	w.partial = append(w.partial, p...)
	for {
		line, rest, whole := bytes.Cut(w.partial, []byte("\n"))
		if !whole {
			break
		}
		w.partial = rest
		if err := ruleIn(line); err != nil {
			w.refused(err)
		}
	}
	return len(p), nil
}

func ruleIn(line []byte) *Error {
	var m message
	if bytes.HasPrefix(line, []byte("{")) && json.Unmarshal(line, &m) == nil { // as from check
		line = []byte(m.Text)
	}
	found := refusedByRule.FindSubmatch(bytes.TrimSpace(line))
	if found == nil {
		return nil
	}
	said := string(found[3])
	switch {
	case string(found[1]) == "Save":
		// It is there already, as restic gives each file a name of its own. So it was sent, and
		// only the answer was lost. The next attempt sends what is left.
		return notReported(Offline, "the connection was lost when a file had been sent, and the storage does not let it be sent again: %s", said)
	case string(found[2]) == "lock":
		return notReported(LocksKept, "the storage does not let restic remove its own lock: %s", said)
	}
	return notReported(KeptByTarget, "the storage does not let old files be removed: %s", said)
}
