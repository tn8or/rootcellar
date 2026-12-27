// SPDX-License-Identifier: MPL-2.0

// Package code makes random codes for people to type, and reads what they typed.
package code

import (
	"crypto/rand"
	"slices"
	"strings"
	"unicode"
)

const (
	base32    = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567" // 5 bits for each character
	groupSize = 4
)

// Format is the look of a code: groups of 4 characters with dashes between them.
type Format struct {
	Groups    int
	LowerCase bool
}

// New returns a random code, with 20 bits in each group.
func (f Format) New() string {
	b := make([]byte, f.Groups*groupSize)
	rand.Read(b) // never fails
	for i := range b {
		// 256 is a multiple of 32, so every character is equally likely.
		b[i] = base32[int(b[i])%len(base32)]
	}
	return f.write(string(b))
}

// Normalize returns a typed or pasted code as New wrote it. Letter case, white space
// and dashes of any kind do not matter. What cannot be a code is returned without
// surrounding white space.
func (f Format) Normalize(typed string) string {
	bare := strings.Map(func(r rune) rune {
		// Cf has the soft hyphen and characters without width. The minus sign
		// is not among the dashes.
		if unicode.IsSpace(r) || unicode.In(r, unicode.Pd, unicode.Cf) || r == '\u2212' {
			return -1
		}
		return unicode.ToUpper(r)
	}, typed)
	if len(bare) != f.Groups*groupSize || strings.Trim(bare, base32) != "" {
		return strings.TrimSpace(typed)
	}
	return f.write(bare)
}

// write returns the characters of a code, which are in upper case, in this format.
func (f Format) write(bare string) string {
	if f.LowerCase {
		bare = strings.ToLower(bare)
	}
	var groups []string
	for g := range slices.Chunk([]byte(bare), groupSize) {
		groups = append(groups, string(g))
	}
	return strings.Join(groups, "-")
}
