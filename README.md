# womm - Works On My Machine

Run your checks locally. Mark the commit on GitHub only if they pass.

womm is a command line tool that runs a project's checks on your own machine and, only if they pass, marks the exact commit as passed on GitHub. That mark can then allow a merge or a release. It is for solo developers and small trusted teams who do not want to pay for CI minutes.

## Status

womm is being built in the open and there is nothing to install yet. The [build plan](docs/plan.md) describes what the first version will do and the order it is being built in.

## What the mark means

The mark is self-reported. Anyone with write access to a repository can post one by hand, so it is not independent proof. Use womm where the people who can push are trusted, and use cloud CI where they are not.

## Support

womm has one maintainer and is supported on a best effort basis, with no promised response time.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). To report a security problem, see [SECURITY.md](SECURITY.md).

## Licence

[MIT](LICENSE)
