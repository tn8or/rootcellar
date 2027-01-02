# Releases and version numbers

## To make a release

1. Write what is new in `docs/releases/<version>.md`, which becomes the text of the release.
2. Write the version, such as `0.3.0`, in the file `VERSION`.
3. Merge that to `main`.

`.github/workflows/release.yml` does the rest. It runs all tests, builds every file with that version, has the Mac app signed and notarized, and only then makes the tag `v0.3.0` and the release. It takes up to an hour or so. If something fails, nothing is released. Run the failed jobs again on the page of the run, or correct it and merge a change of `VERSION` again.

Homebrew needs nothing more: [tn8or/homebrew-tap](https://github.com/tn8or/homebrew-tap) looks for a new release by itself every hour.

## The numbers

- **A release** has three numbers, as in `0.2.0`. The first one was 0.2.0, as the builds on `dev` before it were 0.1.N.
- **A build from `main` after it,** on the release `dev`, has the number of the run as a fourth: `0.2.0.57`. It is newer than 0.2.0, and older than both 0.2.1 and 0.3.0.
- **`rootcellar version`** says `v0.2.0` for a release. For other builds, it says `v0.2.1-0.<time>-<commit>`, which Go makes from the tags: on the way to 0.2.1. Without the tags, as in a copy of only the newest commit, it is `v0.0.0-<time>-<commit>`, and older than any release.

The app and `install` compare these numbers to tell which of two versions is newer. So a computer with a build from `dev` can go to the next release with "Update…", and the other way round. `.github/version.sh` finds the number for the workflows, and says more about how.

## The release `dev`

It is replaced on every change of `main`, and is for testing. Its links stay the same. Whoever wants the releases should download from [the newest one](https://github.com/tn8or/rootcellar/releases/latest).
