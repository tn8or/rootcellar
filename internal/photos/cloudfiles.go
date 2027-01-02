// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/tn8or/rootcellar/internal/cloud"
)

// CloudOpener returns what fetches files that are only in the cloud, or nil if this is not
// the Mac app. It is the same program as for the Photos library, as that also needs Apple's own
// languages to free the space.
func CloudOpener() func(ctx context.Context, folder string) (cloud.Service, error) {
	if runtime.GOOS != "darwin" {
		return nil
	}
	program, err := os.Executable()
	if err != nil {
		return nil
	}
	helper, err := Helper(program)
	if err != nil {
		return nil
	}
	return func(ctx context.Context, folder string) (cloud.Service, error) {
		s, err := OpenHelper(ctx, helper, folder)
		if err != nil {
			return nil, err
		}
		return CloudFiles(s), nil
	}
}

// CloudFiles is what OpenHelper returned, for files instead of photos.
func CloudFiles(s Source) cloud.Service { return cloudFiles{s.(source)} }

type cloudFiles struct{ source }

func (c cloudFiles) Free(ctx context.Context) (int64, error) {
	s, err := c.Space(ctx)
	return s.Free, about(err)
}

func (c cloudFiles) Download(ctx context.Context, path string, size, floor int64) error {
	return about(c.ask(ctx, request{Do: "download", To: path, Size: size, Floor: floor}, nil))
}

func (c cloudFiles) Evict(ctx context.Context, path string) error {
	return about(c.ask(ctx, request{Do: "evict", To: path}, nil))
}

// about is the error for package cloud.
func about(err error) error {
	switch {
	case errors.Is(err, ErrStopped):
		return fmt.Errorf("%w: %v", cloud.ErrStopped, err)
	case errors.Is(err, ErrNoSpace):
		return cloud.ErrNoSpace
	case errors.Is(err, ErrNoCloud): // which speaks of iCloud
		return fmt.Errorf("%w: %s", cloud.ErrBusy, strings.TrimPrefix(err.Error(), ErrNoCloud.Error()+": "))
	}
	return err
}
