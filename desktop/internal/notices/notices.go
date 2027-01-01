// SPDX-License-Identifier: MPL-2.0

// Package notices has the licences of what others made and Rootcellar has in it.
package notices

import _ "embed"

// Text is THIRD-PARTY-NOTICES.txt. Its test makes it, and fails when it is out of date:
//
//	cd desktop && go test ./internal/notices -update
//
//go:embed THIRD-PARTY-NOTICES.txt
var Text string
