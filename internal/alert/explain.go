// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"strings"

	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
)

// explanation tells about a kind of failure to someone who does not know restic.
// In the texts, {folder} is the folder with its name, and {work} is what failed.
type explanation struct {
	name     string // in the state, so it must never change
	atOnce   bool   // it does not go away by itself
	title    string // the end of "Rootcellar on laptop: "
	happened string
	todo     string
}

const (
	unknownName = "unknown"
	damagedName = "damaged"
)

// explanations has what we know of. A kind that is not here is like Unknown, so
// that it is never silent.
var explanations = map[restic.Kind]explanation{
	restic.Unknown: {
		name:     unknownName,
		title:    "{work} fails",
		happened: "Something went wrong that Rootcellar does not recognise.",
		todo:     "Read the technical message below, or show it to someone who can help. Rootcellar keeps trying.",
	},
	restic.Offline: {
		name:     "offline",
		title:    "the backup storage cannot be reached",
		happened: "The place where the backups are kept does not answer, so no backup can be made.",
		todo:     "Check that this computer is online. If the backups go to a disk or to another computer, check that it is turned on and connected. Rootcellar keeps trying.",
	},
	restic.Locked: {
		name:     "locked",
		title:    "{work} is blocked",
		happened: "Another backup program is using the backups, or one was cut off and left them locked.",
		todo:     "Make sure that no other program or computer uses the same backups, and restart this computer. Rootcellar keeps trying.",
	},
	restic.Interrupted: {
		name:     "interrupted",
		title:    "{work} is cut off",
		happened: "The work was stopped before it was done.",
		todo:     "Leave this computer on, awake and online until it is done. Rootcellar keeps trying.",
	},
	restic.LocalDiskFull: {
		name:     "local-disk-full",
		title:    "the disk of this computer is full",
		happened: "Rootcellar needs some free space on this computer to work, and there is none.",
		todo:     "Free some space on this computer, for example by emptying the trash. Rootcellar keeps trying.",
	},
	restic.SourceExcluded: {
		name:     "source-excluded",
		title:    "the rules leave out everything in {folder}",
		happened: "The rules for what to leave out match every file, so there is nothing to back up.",
		todo:     "Change the exclude rules in the configuration, or remove the folder from it.",
	},
	restic.AuthRejected: {
		name:     "auth-rejected",
		atOnce:   true,
		title:    "the backup storage rejects the login",
		happened: "The server where the backups are kept does not let this computer in, so no backup can be made.",
		todo:     "Check that the account on the server still exists and is open, and that this computer's SSH key is still on its list of allowed keys.",
	},
	restic.HostKeyChanged: {
		name:     "host-key-changed",
		atOnce:   true,
		title:    "the backup server has changed its identity",
		happened: "The server does not have the key that was approved during setup. It may have been replaced, or another computer may be pretending to be it. No backup is made until this is settled.",
		todo:     `Ask those who run the server if they have changed its key. When they have confirmed it, open a terminal and run "rootcellar trust-server", which shows the old and the new key and asks if you trust it.`,
	},
	restic.TargetFull: {
		name:     "target-full",
		atOnce:   true,
		title:    "the backup storage is full",
		happened: "There is no room for new backups.",
		todo:     "Get more space, or remove other files from the storage. Do not delete files in the backup folder itself, as that can destroy every backup.",
	},
	restic.SourceMissing: {
		name:     "source-missing",
		atOnce:   true,
		title:    "{folder} is missing",
		happened: "The folder is not there, so it cannot be backed up. The backups that were made before are not affected.",
		todo:     "If it was moved or renamed, change its path in the configuration. If it is on a disk, connect the disk. If it was deleted by mistake, restore it from a backup. If you no longer need it, remove it from the configuration.",
	},
	restic.SourceUnreadable: {
		name:     "source-unreadable",
		atOnce:   true,
		title:    "{folder} cannot be read",
		happened: "Rootcellar is not allowed to open the folder, so it is not backed up.",
		todo:     "Give Rootcellar access to it. On a Mac, open System Settings, Privacy & Security, Full Disk Access, and turn it on for Rootcellar.",
	},
	restic.WrongPassword: {
		name:     "wrong-password",
		atOnce:   true,
		title:    "this computer can no longer open the backups",
		happened: "The backups are encrypted, and the key that is stored on this computer does not open them.",
		todo:     `Find your recovery code, open a terminal and run "rootcellar setup --join". Never send the code to anyone.`,
	},
	restic.NoRepository: {
		name:     "no-repository",
		atOnce:   true,
		title:    "the backups are gone from the backup storage",
		happened: "The storage answers, but there are no backups where they should be.",
		todo:     "Check that the target in the configuration is right, and that nobody has moved or deleted the backups. If they were deleted, look for a snapshot or a trash folder at the storage before you do anything else.",
	},
	restic.Damaged: {
		name:     damagedName,
		atOnce:   true,
		title:    "the backups are damaged",
		happened: "Some of the stored data is missing or wrong, so some files may not be possible to restore. " + paused,
		todo:     resume,
	},
}

// trialDamage replaces the explanation of Damaged when a trial restore found it.
var trialDamage = explanation{
	name:     damagedName,
	atOnce:   true,
	title:    "a trial restore shows that backups are damaged",
	happened: "Rootcellar restored a few files as a test, and at least one was wrong or could not be read. " + paused,
	todo:     resume,
}

// noCause explains a folder without backups when no open problem does, for example
// because another folder got through to the storage in the meantime.
var noCause = explanation{
	happened: "The backup of the folder has not been completed, although other backups may work.",
	todo:     "A large folder can take many hours the first time. Leave this computer on, awake and online until it is done. If that does not help, show the technical message below to someone who can help. Rootcellar keeps trying.",
}

const (
	paused = "Cleanup is paused, so nothing is deleted from the backups until you start it again."
	resume = `Take good care of the original files. Open a terminal and run "rootcellar check". When it finds no damage, or someone has helped you with what it finds, run "rootcellar resume-cleanup".`
)

// nameOf returns the name of kind in the state.
func nameOf(kind restic.Kind) string {
	if e, ok := explanations[kind]; ok {
		return e.name
	}
	return unknownName
}

// explain returns the explanation of a problem with the names filled in. kind is
// its name in the state.
func explain(problem, kind string) explanation {
	found := explanations[restic.Unknown]
	for _, e := range explanations {
		if e.name == kind {
			found = e
		}
	}
	if problem == engine.TrialProblem && kind == damagedName {
		found = trialDamage
	}

	folder, work := "a folder", "the backup"
	if path, ok := strings.CutPrefix(problem, engine.FolderProblem); ok {
		folder = "the folder " + quote(path)
		work = "the backup of " + folder
	} else if problem == engine.RepositoryProblem {
		work = "the cleanup or check of the backups"
	} else if problem == engine.TrialProblem {
		work = "the trial restore"
	}
	found.title = strings.NewReplacer("{folder}", folder, "{work}", work).Replace(found.title)
	return found
}
