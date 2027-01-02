// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
)

// explanation tells about a kind of failure to someone who does not know restic.
// In the texts, {folder} is the folder with its name, and {work} is what failed.
type explanation struct {
	atOnce   bool   // it does not go away by itself
	title    string // the end of "Rootcellar on laptop: "
	happened string
	todo     string

	// after is how old the problem must be before there is a mail, if atOnce is set. It is
	// for what a person may be about to solve, or that soon goes away.
	after time.Duration
	// macJob is added to todo for the background job on a Mac, which gets a permission
	// only when it starts.
	macJob string
}

const (
	settleFor = 15 * time.Minute
	// StartAgain ends what to do where only a start of the background job helps.
	StartAgain = ` Then run "rootcellar restart".`
)

// explanations has what we know of. A kind that is not here is like Unknown, so
// that it is never silent.
var explanations = map[restic.Kind]explanation{
	restic.Unknown: {
		title:    "{work} fails",
		happened: "Something went wrong that Rootcellar does not recognise.",
		todo:     "Read the technical message below, or show it to someone who can help. Rootcellar keeps trying.",
	},
	restic.Offline: {
		title:    "the backup storage cannot be reached",
		happened: "The place where the backups are kept does not answer.",
		todo:     "Check that this computer is online. If the backups go to a disk or to another computer, check that it is turned on and connected. Rootcellar keeps trying.",
	},
	restic.Locked: {
		title:    "{work} is blocked",
		happened: "Another backup program is using the backups, or one was cut off and left them locked.",
		todo:     "Make sure that no other program or computer uses the same backups, and restart this computer. Rootcellar keeps trying.",
	},
	restic.Interrupted: {
		title:    "{work} is cut off",
		happened: "The work was stopped before it was done.",
		todo:     "Leave this computer on, awake and online until it is done. Rootcellar keeps trying.",
	},
	restic.LocalDiskFull: {
		title:    "the disk of this computer is full",
		happened: "Rootcellar needs some free space on this computer to work, and there is none.",
		todo:     "Free some space on this computer, for example by emptying the trash. Rootcellar keeps trying.",
	},
	restic.SourceExcluded: {
		title:    "the rules leave out everything in {folder}",
		happened: "The rules for what to leave out match every file, so there is nothing to back up. Files that are only in the cloud, as OneDrive and iCloud can keep them, are left out too.",
		todo:     "Change the exclude rules in the configuration, or remove the folder from it. If its files are only in the cloud, ask OneDrive or iCloud to always keep them on this computer, or set cloud_files to true.",
	},
	restic.AuthRejected: {
		atOnce:   true,
		title:    "the backup storage rejects the login",
		happened: "The server where the backups are kept does not let this computer in, so no backup can be made.",
		todo:     "Check that the account on the server still exists and is open, and that this computer's SSH key is still on its list of allowed keys.",
	},
	restic.HostKeyChanged: {
		atOnce:   true,
		title:    "the backup server has changed its identity",
		happened: "The server does not have the key that was approved during setup. It may have been replaced, or another computer may be pretending to be it. No backup is made until this is settled.",
		todo:     `Ask those who run the server if they have changed its key. When they have confirmed it, open a terminal and run "rootcellar trust-server", which shows the old and the new key and asks if you trust it.`,
	},
	restic.TargetFull: {
		atOnce:   true,
		title:    "the backup storage is full",
		happened: "There is no room for new backups.",
		todo:     "Get more space, or remove other files from the storage. Do not delete files in the backup folder itself, as that can destroy every backup.",
	},
	restic.SourceMissing: {
		atOnce:   true,
		title:    "{folder} is missing",
		happened: "The folder is not there, so it cannot be backed up. The backups that were made before are not affected.",
		todo:     "If it was moved or renamed, change its path in the configuration. If it is on a disk, connect the disk. If it was deleted by mistake, restore it from a backup. If you no longer need it, remove it from the configuration.",
	},
	restic.SourceUnreadable: {
		atOnce:   true,
		title:    "{folder} cannot be read",
		happened: "Rootcellar is not allowed to open the folder, so it is not backed up.",
		todo:     "Give Rootcellar access to it. On a Mac, open System Settings, Privacy & Security, Full Disk Access, and turn it on for Rootcellar.",
		macJob:   StartAgain,
	},
	restic.NoFullAccess: {
		atOnce:   true,
		after:    settleFor,
		title:    "macOS does not let Rootcellar read all files",
		happened: `Rootcellar does not have Full Disk Access. Without it, macOS keeps some files from Rootcellar, such as those of Mail, Messages and Safari, so they are not backed up. Other folders, such as Documents and Desktop, may be kept from it too. Everything that Rootcellar can read is still backed up. "rootcellar status --files" lists what could not be read.`,
		todo:     "Open System Settings, Privacy & Security, Full Disk Access, and turn on Rootcellar. If it is not in the list, click + and choose it. If macOS offers to give access to some folders only, choose full access." + StartAgain + " If you can do without the files of Mail, Messages and Safari, you can instead add ~/Library/Mail, ~/Library/Messages and ~/Library/Safari to exclude in the configuration, and restart in the same way. That also ends this message.",
	},
	restic.WaitsForAccess: {
		atOnce:   true,
		after:    settleFor,
		title:    "the first backup waits for Full Disk Access",
		happened: "Nothing is backed up yet. macOS keeps some files from Rootcellar until it has Full Disk Access, and would ask about one folder after the other if the backup began without it.",
		todo:     "Open System Settings, Privacy & Security, Full Disk Access, and turn on Rootcellar. If it is not in the list, click + and choose it. If macOS offers to give access to some folders only, choose full access." + StartAgain + " To back up without the access, run \"rootcellar backup\" instead. Then macOS may ask about some folders, and files such as those of Mail, Messages and Safari are not backed up.",
	},
	restic.CannotStart: {
		atOnce:   true,
		after:    settleFor,
		title:    "Rootcellar cannot start the backups",
		happened: "Something that Rootcellar needs is missing or cannot be used, such as its key to the backups, so no backups are made. The technical message below tells what it is.",
		todo:     "Solve what the technical message below tells, or show it to someone who can help. Rootcellar tries again every minute.",
	},
	restic.TargetRefused: {
		atOnce:   true,
		title:    "Rootcellar is not allowed to open the backup storage",
		happened: "The folder where the backups are kept is there, but the system refuses Rootcellar access to it, so no backup can be made.",
		todo:     "Give Rootcellar access to the folder. On a Mac, open System Settings, Privacy & Security, Full Disk Access, and turn it on for Rootcellar.",
		macJob:   StartAgain,
	},
	restic.KeyRejected: {
		atOnce:   true,
		title:    "the backup storage rejects the access key",
		happened: "The storage answers, but it does not accept the access key of this computer, or does not let it read and write in the bucket. Some storages say the same when there is no such bucket. No backup can be made.",
		todo:     `Check at the storage provider that the bucket and the key are still there, and that the key may read and write objects in it. Check the name of the bucket in the configuration too. If the key is the problem, make a new one there. Then open a terminal and run "rootcellar setup --bucket-key", which asks for it. Rootcellar keeps trying.`,
	},
	restic.NoBucket: {
		atOnce:   true,
		title:    "the bucket for the backups is not there",
		happened: "The storage answers, but it has no bucket with the name in the configuration. It may have been deleted or renamed, and the backups with it.",
		todo:     "Check at the storage provider that the bucket is still there, and that the target in the configuration is right. If the bucket was deleted, ask the provider if it can be brought back before you do anything else.",
	},
	restic.LocksKept: {
		atOnce:   true,
		title:    "a rule of the backup storage stops the backups",
		happened: "The bucket has a rule against deletion that covers too much. Rootcellar makes a small file in the folder locks each time it works, and must be able to delete it again.",
		todo:     "Change the rule at the storage provider, so that it only covers config, data/, keys/ and snapshots/ in the folder of the backups, and not locks/ or index/. Rootcellar keeps trying.",
	},
	restic.PhotosRefused: {
		atOnce:   true,
		title:    "macOS does not let Rootcellar read the Photos library",
		happened: "Rootcellar needs full access to the Photos library to back it up. It only reads the library. Everything else is still backed up.",
		todo:     "Open System Settings, Privacy & Security, Photos, and give Rootcellar full access. If Rootcellar is not in the list, it asks again by itself within an hour, and a window then shows on this Mac. To ask now, run \"rootcellar backup photos\".",
		macJob:   StartAgain,
	},
	restic.PhotosIncomplete: {
		title:    "not all photos are in the backup yet",
		happened: "Some photos and videos are only in iCloud, and cannot be fetched now. Those that were fetched are backed up, and so is everything else.",
		todo:     "The technical message below tells what is in the way. If it is the space, free some on this Mac, or set a lower keep_free for photos in the configuration. If it is iCloud, check that this Mac is online and signed in to iCloud. Rootcellar keeps trying.",
	},
	restic.WrongPassword: {
		atOnce:   true,
		title:    "this computer can no longer open the backups",
		happened: "The backups are encrypted, and the key that is stored on this computer does not open them.",
		todo:     `Find the recovery code, open a terminal and run "rootcellar setup --join", which asks for it. If another person made the setup for you, that person has the code, so ask them for help. Give it to nobody else.`,
	},
	restic.NoRepository: {
		atOnce:   true,
		title:    "the backups are gone from the backup storage",
		happened: "The storage answers, but there are no backups where they should be.",
		todo:     "Check that the target in the configuration is right, that the right disk is connected if the backups go to one, and that nobody has moved or deleted the backups. If they were deleted, look for a snapshot or a trash folder at the storage before you do anything else.",
	},
	restic.Damaged: {
		atOnce:   true,
		title:    "the backups are damaged",
		happened: "Some of the stored data is missing or wrong, so some files may not be possible to restore. " + paused,
		todo:     resume,
	},
}

// noCause explains what is overdue when there is no better reason, for example
// because another folder got through to the storage in the meantime.
var noCause = explanation{
	happened: "It has not been completed, although other work may succeed.",
	todo:     "The backup of a large folder can take many hours the first time. Leave this computer on, awake and online until it is done. If that does not help, show the technical message below to someone who can help. Rootcellar keeps trying.",
}

const (
	paused = "Cleanup is paused, so nothing is deleted from the backups until you start it again."
	resume = `Take good care of the original files. Open a terminal and run "rootcellar check", which now reads all data in the backups and can take long. If it finds damage, show what it says to someone who can help, and run it again after that. When it finds none, run "rootcellar resume-cleanup".`
)

// upkeep has the names of what is done besides the backups, and what a mail calls
// it when it is overdue.
var upkeep = map[string]struct{ work, title string }{
	engine.ForgetJob: {"the removal of old backups", "old backups have not been removed for too long"},
	engine.PruneJob:  {"the freeing of unused space", "unused space has not been freed for too long"},
	engine.CheckJob:  {"the check of the backups", "the backups have not been checked for too long"},
	engine.TrialJob:  {"the trial restore", "no trial restore has succeeded for too long"},
}

// explain returns the explanation of a kind, which is given by its name, with the
// names filled in. problem is a key in the state.
func explain(problem, kind string) explanation {
	found := explanations[restic.Unknown]
	for k, e := range explanations {
		if k.String() == kind {
			found = e
		}
	}
	folder, work := "a folder", "the backup"
	if path := folderOf(problem); path != "" {
		folder = "the folder " + quote(path)
		work = "the backup of " + folder
	} else if name, ok := strings.CutPrefix(problem, overdueProblem); ok {
		work = upkeep[name].work
	}
	found.title = strings.NewReplacer("{folder}", folder, "{work}", work).Replace(found.title)
	return found
}

// explain is the function explain, for the problems of this Alerter.
func (a *Alerter) explain(problem, kind string) explanation {
	e := explain(problem, kind)
	if path := folderOf(problem); path != "" {
		e.title = strings.Replace(e.title, "the folder "+quote(path), a.folder(path), 1)
	}
	if a.MacJob {
		e.todo += e.macJob
	}
	return e
}
