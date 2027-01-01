// SPDX-License-Identifier: MPL-2.0

package bundle

// Version is the version of restic that everything here is about.
const Version = "0.19.1"

const releaseURL = "https://github.com/restic/restic/releases/download/v" + Version + "/"

// asset is a file of the release. archiveSum is from its SHA256SUMS, which was
// used to check the archive that programSum was made from.
type asset struct {
	name                   string
	archiveSum, programSum string // SHA-256 in hex
}

var windowsAMD64 = asset{
	"restic_" + Version + "_windows_amd64.zip",
	"da948ad707ed690426473aaba2046cd61f8f90f6f0e7dab6be0d5796531de67d",
	"b0dd1fd21eea5d8fe1325f55f7118213c21f36de8a261e04c0624a5ab9fd7830",
}

// assets are by GOOS and GOARCH.
var assets = map[string]asset{
	"darwin_amd64": {
		"restic_" + Version + "_darwin_amd64.bz2",
		"c38d579622cf602f665234c5a8c315030b6cf70656028fe6dc29a786b60e5f35",
		"b2b553b402b9971b0c3f673d880397a421526f55a08f21fe5b82b5dd9e049a08",
	},
	"darwin_arm64": {
		"restic_" + Version + "_darwin_arm64.bz2",
		"7be0a144ccc377880f294204aa271d76e4b79554b42a751151d425ce6ebac143",
		"06582569ff2f10e1935a6f12187c76db02f0bae99e6e54098f2cdc374766d768",
	},
	"linux_amd64": {
		"restic_" + Version + "_linux_amd64.bz2",
		"f415415624dcc452f2a02b8c33641791a8c6d6d3b65bbb3543fcf9a25151585c",
		"20d4142678d0d95ec11a4759def1b73fd9190abc9ca19e4b62d067c0b387e639",
	},
	"linux_arm64": {
		"restic_" + Version + "_linux_arm64.bz2",
		"a5f64aaab53d51e311fa3829124c5b703f2d14cf187d8640b6be3b2b49376465",
		"2fb45ac6f9071b6f20eb883953a188f9e7c7cb6bbe43c67a2e47ada4e85ee7f0",
	},
	"windows_amd64": windowsAMD64,
	// The release has no program for Windows on ARM, which runs this one.
	"windows_arm64": windowsAMD64,
}
