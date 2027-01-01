// SPDX-License-Identifier: MPL-2.0

package restic

import "github.com/tn8or/rootcellar/internal/account"

// CanSnapshot tells whether Repo.Snapshot can be set: Windows only lets SYSTEM and
// administrators make shadow copies. Tests replace it.
var CanSnapshot = account.IsAdministrator
