# womm - Works On My Machine

Run your checks locally. Mark the commit on GitHub only if they pass.

womm is a command line tool that runs a project's checks on your own machine and, only if they pass, marks the exact commit as passed on GitHub. That mark can then allow a merge or a release. It is for solo developers and small trusted teams who do not want to pay for CI minutes.

## Status

womm is being built in the open and there is nothing to install yet. The [build plan](docs/plan.md) describes what the first version will do and the order it is being built in.

## What the mark means

The mark is self-reported. Anyone with write access to a repository can post one by hand, so it is not independent proof. Use womm where the people who can push are trusted, and use cloud CI where they are not.

## Known limits

womm saves the pass of each check, so that a later run can use it again as long as nothing that the check depends on has changed. No run uses one again yet. womm notices a change in the files, commands and variables that `womm.yml` names, but not in these two:

- **Git settings that are in no commit,** such as those in your `~/.gitconfig` or in the project's `.git` folder. womm notices what they do to the content of a file, and nothing else. Say a check runs `git diff --check HEAD~1` and passes, because `core.whitespace` in your `~/.gitconfig` allows spaces at the end of a line. If you remove that setting, the check would fail, but womm would use its old pass.
- **Settings of other tools in your home folder,** such as `~/.npmrc`. If a check passes with the package registry that is named there and you then name another one, womm would use the old pass too.

If a check depends on such a setting, let a command under `versions` in `womm.yml` print it, such as `git config core.whitespace || true` or `npm config get registry`. What these commands print counts, so every check runs again after a change. Do not print a password or a token, because womm keeps the output in its logs.

## Support

womm has one maintainer and is supported on a best effort basis, with no promised response time.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). To report a security problem, see [SECURITY.md](SECURITY.md).

## Licence

[MIT](LICENSE)
