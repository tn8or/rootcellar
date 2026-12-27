# Rootcellar

Cross-platform backup client for Windows and macOS.

Rootcellar takes encrypted backups of the folders you choose to a Hetzner Storage Box, another SFTP server or a mounted folder. It runs in the background and only writes to you when something needs your attention. [restic](https://restic.net) does the encryption, deduplication and snapshots, so you can always get your files back without Rootcellar.

**Status:** early. The backup engine works from the command line, but it is not yet for real data, and there is no installer.

- [Design for version 1](docs/design.md)
- [Plan for stage 1: the backup engine](docs/superpowers/plans/2026-12-27-backup-engine.md)
- [How restic behaves: test results](docs/restic-behaviour.md)
- [The website, rootcellar.dk](site/README.md)

## Try it

You need [Go](https://go.dev) 1.27 and an `ssh` program, which macOS and Windows have. Use folders that you can do without.

```sh
go build ./cmd/rootcellar
./rootcellar setup      # the first time, writes an example configuration and says where
./rootcellar setup      # when you have filled it in; downloads restic and makes your recovery code
./rootcellar backup
./rootcellar status
./rootcellar restore latest ~/Documents/letter.txt --to ~/restored
./rootcellar run        # backs up as the configuration says, until you stop it
```

On Windows, write `.\rootcellar` instead. `rootcellar help` lists all commands. With `--data-dir <folder>`, everything but the keys in the macOS keychain stays in that folder.

## License

[MPL 2.0](LICENSE)
