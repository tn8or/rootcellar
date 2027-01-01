// SPDX-License-Identifier: MPL-2.0

// Package photos backs up the Photos library of a Mac, also when only iCloud has the
// originals.
//
// It fetches them in portions to a folder of its own, the staging folder, and lets restic
// back that up. Then each file there is replaced with a placeholder: an empty file with the
// same name, size and time, which takes no space and cannot be read. restic takes it for the
// unchanged file, does not open it, and points to the data that it already has. So every
// snapshot has all photos that were fetched so far, and restore, retention and cleanup work
// as for any other folder.
package photos

import (
	"context"
	"errors"
	"time"
)

// Asset is a photo or video in the Photos library, as the library lists it.
type Asset struct {
	ID       string    `json:"id"` // of this library; it can change
	Created  time.Time `json:"created"`
	Modified time.Time `json:"modified"`
	Favorite bool      `json:"favorite"`
}

// Resource is one file of an asset, such as the original or the edited version.
type Resource struct {
	Type string `json:"type"` // see suffixes
	Name string `json:"name"` // the original file name
}

// Fetched is about a file that Fetch has written.
type Fetched struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Album is an album that the user has made.
type Album struct {
	Title  string   `json:"title"`
	Assets []string `json:"assets"` // their IDs
}

// Space is how much room the disk has.
type Space struct {
	Free int64 `json:"free"`
	// Usable also counts what macOS says that it can remove by itself, such as originals
	// that are in iCloud too.
	Usable int64 `json:"usable"`
}

// Source is the Photos library. It is only read. Its methods may be called at the same time.
type Source interface {
	// Authorize asks the user for access, if that has not been done, and waits for the
	// answer. The error is ErrRefused if there is no full access.
	Authorize(ctx context.Context) error
	Assets(ctx context.Context) ([]Asset, error)
	// CloudIDs returns the IDs that are the same on every computer, for the assets that
	// have one.
	CloudIDs(ctx context.Context, ids []string) (map[string]string, error)
	Resources(ctx context.Context, id string) ([]Resource, error)
	// Fetch writes a resource to the new file to, from iCloud if need be. It gives up with
	// ErrNoSpace when less than floor bytes are free.
	Fetch(ctx context.Context, id string, r Resource, to string, floor int64) (Fetched, error)
	Albums(ctx context.Context) ([]Album, error)
	Space(ctx context.Context) (Space, error)
	Close() error
}

// What a Source can fail with. Any other error is about the one asset.
var (
	ErrRefused  = errors.New("macOS does not let Rootcellar read the Photos library")
	ErrNoSpace  = errors.New("there is too little free space on this computer")
	ErrNoCloud  = errors.New("iCloud cannot be reached")
	ErrNoAnswer = errors.New("nobody has answered whether Rootcellar may read the Photos library")
	ErrStopped  = errors.New("the program that reads the Photos library has stopped")
)
