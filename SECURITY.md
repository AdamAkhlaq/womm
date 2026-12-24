# Security policy

## Reporting a vulnerability

Please report security problems privately, not in a public issue.

Use GitHub's private vulnerability reporting: open the repository's [Security tab](https://github.com/AdamAkhlaq/womm/security) and choose "Report a vulnerability", or go straight to the [report form](https://github.com/AdamAkhlaq/womm/security/advisories/new).

Say what you found, how to reproduce it, and which version or commit you tested. womm has one maintainer and reports are handled on a best effort basis, with no promised response time. You will be told when the report has been read and when a fix is released.

## Supported versions

No version has been released yet. Once releases begin, fixes go into the latest release only.

## What is in scope

A report is in scope when womm does something its documentation says it never does. Examples:

- marking a commit as passed when its checks did not pass
- sending a GitHub token anywhere other than GitHub, or exposing it to a check
- posting output that should have been cleaned of secrets
- writing into the project folder during a run

## Known limits that are not vulnerabilities

These are properties of the design, and the documentation states them openly:

- The mark is self-reported. Anyone with write access to a repository can post a `womm` status by hand.
- Checks run as the developer, with the developer's full access to the machine and network. womm is not a sandbox.
- A pull request can change `womm.yml` and so weaken its own gate. Review changes to it as you would review code.
