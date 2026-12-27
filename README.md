# Rootcellar

Cross-platform backup client for Windows and macOS.

Rootcellar takes encrypted backups of the folders you choose to a Hetzner Storage Box, another SFTP server or a mounted folder. It runs in the background and only writes to you when something needs your attention. [restic](https://restic.net) does the encryption, deduplication and snapshots, so you can always get your files back without Rootcellar.

**Status:** planning. There is nothing to install yet.

- [Design for version 1](docs/design.md)
- [Plan for stage 1: the backup engine](docs/superpowers/plans/2026-12-27-backup-engine.md)
- [How restic behaves: test results](docs/restic-behaviour.md)
- [The website, rootcellar.dk](site/README.md)

## License

[MPL 2.0](LICENSE)
