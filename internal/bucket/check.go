// SPDX-License-Identifier: MPL-2.0

package bucket

import (
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
)

// checkTime is how long the storage gets to answer.
const checkTime = 30 * time.Second

// region is what most storages take for any. Amazon wants the right one, and then says so, which
// Check leaves to restic.
const region = "us-east-1"

// client does not follow a redirect, as the signature is only for one host.
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Check asks for a list of one object in t, as restic needs to do. It returns a *restic.Error
// if the storage cannot be reached, or refuses the keys, or does not have the bucket. An answer
// that it does not know is no error.
func Check(ctx context.Context, t config.Target, k Keys) error {
	limited, cancel := context.WithTimeout(ctx, checkTime)
	defer cancel()
	query := url.Values{"list-type": {"2"}, "max-keys": {"1"}}
	if t.Path != "" {
		query.Set("prefix", t.Path+"/")
	}
	r, err := http.NewRequestWithContext(limited, http.MethodGet, t.StorageURL("/"+t.Bucket)+"/?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	sign(r, k, region, time.Now())
	failed := func(kind restic.Kind, format string, args ...any) error {
		if ctx.Err() != nil {
			kind = restic.Interrupted
		}
		return &restic.Error{Kind: kind, ExitCode: -1, Message: fmt.Sprintf(format, args...)}
	}
	answer, err := client.Do(r)
	if err != nil {
		if e := (*url.Error)(nil); errors.As(err, &e) {
			err = e.Err // without the whole address
		}
		return failed(restic.Offline, "the storage %s does not answer: %v", t.Host, err)
	}
	defer answer.Body.Close()
	if answer.StatusCode == http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(answer.Body, 64<<10))
	if err != nil {
		return failed(restic.Offline, "the storage %s stopped in the middle of its answer: %v", t.Host, err)
	}
	var said struct{ Code, Message string }
	xml.Unmarshal(body, &said) // what is no XML has no code
	why := fmt.Sprintf("%s (%s, HTTP %d)", strings.TrimSpace(cmp.Or(said.Message, "no reason given")), said.Code, answer.StatusCode)
	if said.Code == "InvalidArgument" && strings.Contains(said.Message, "access key") {
		said.Code = "InvalidAccessKeyId" // R2, when the ID has another length than its own
	}
	switch said.Code {
	case "NoSuchBucket", "InvalidBucketName":
		return failed(restic.NoBucket, "the storage %s has no bucket %s: %s", t.Host, t.Bucket, why)
	case "RequestTimeTooSkewed":
		return failed(restic.CannotStart, "the clock of this computer is wrong, so the storage %s refuses it. Set the clock: %s", t.Host, why)
	case "Unauthorized", "InvalidAccessKeyId", "SignatureDoesNotMatch", "AccessDenied", "NotEntitled", "AllAccessDisabled", "AccountProblem", "ExpiredToken", "InvalidToken":
		return failed(restic.KeyRejected, "the storage %s refuses the access key for the bucket %s: %s", t.Host, t.Bucket, why)
	}
	return nil
}
