# Check fingerprint

30 December 2026

These choices add to section 8 of the [build plan](../plan.md) and follow the note on the [setup fingerprint](2026-12-29-setup-fingerprint.md). None of them changes a decision in the plan. They describe `OfCheck` in `internal/fingerprint`, which makes the hash by which the pass of a check is found. How a run gathers the input is in the note on [what a run tests](2026-12-29-what-a-run-tests.md#the-fingerprints-of-the-checks).

Every doubt is settled by the first principle, never a false pass. Two checks that could end differently must not share a fingerprint. One that changes too often only costs one more run.

The setup note says how values become a hash, what a number, a text, a list, a yes and a no are, how files, versions, machine type, environment and copied files are written, and how secrets are kept out of messages. All of that holds here and is not repeated.

## The format

These come in addition to the table in the setup note. Each starts with the text `womm`, the format version and its label in the same way. The format version is 3, as said below.

| What | Label | Fields |
| --- | --- | --- |
| Definition of a check | `check definition` | `run` as a text, `dir` as a text, which is empty if there is none, the timeout in nanoseconds as a number, whether the check uses git as a yes or a no, and after a yes the text `sha1` or `sha256`, the commit as a text, whether the clean copy has a `shallow` file as a yes or a no, and the list of its lines as texts. An empty file has one line, which is empty, and a file that is not there has none. Then the list of needs: for each its name and its fingerprint, both as texts. Then the lists of `before`, `after` and `ports`, each of texts |
| Setup of a check | `check setup` | A yes and the setup fingerprint as a text, or a no and nothing after it if the project has no setup |
| Check fingerprint | `check` | For each of seven parts its name and its hash, both as texts. The names, in this order, are `definition`, `files`, `setup`, `versions`, `machine`, `environment` and `copied files` |

- **The commit** is a text of 40 or 64 lowercase hexadecimal characters. The fingerprints of the setup and of the needs are texts of the 32 bytes themselves.
- **The order:** needs and ports are sorted by the bytes of their names, and the lines of the `shallow` file by their own bytes. `before` and `after` stay as they are given.
- **No part of a check can be taken for a part of a setup** where the two differ in form, because `check definition` and `setup definition` are different labels. The five parts that both have are made in the same way, so they are equal when their values are.

## Which part holds what

The plan gives a record seven hashes: files, definition, setup, environment, copied files, versions and machine type. It does not say where the rest goes. **`before`, `after`, the names of the ports, the needs, the commit and how far its history goes belong to the definition.** All but the last two are written in `womm.yml`, and those go with `uses_git`. So a changed definition has several possible causes, also one that is not in `womm.yml`: a new commit, a clone that was deepened, or a needed check whose files changed. What `womm --dry-run` prints must not say more than that.

## What counts

- **Every file that the check depends on counts as for a setup:** path, mode and object id from the commit, and kind and content in the clean copy. A check reads the clean copy and not the objects, so the reasons are the same. When line endings, `ident`, an encoding or a filter give a file other bytes than before, the check runs again although the commit is the same. It does not matter where the setting is, in the project, in the user's git config or in a filter's own program. A setting that changes no listed file on the disk changes nothing here.
- **The patterns in `files` do not count, only what they select.** The plan lists the files and not the patterns. No command is told the patterns, so another list that selects the same files gives the same result. The patterns of a setup count, which only costs a cache now and then. Here it would cost every pass of the check.
- **No files at all is something to be said.** A project with nothing but `womm.yml` has none. The list must then be empty and not nil, because nil is what a list is that nobody gathered.
- **`timeout` counts, unlike that of a setup,** because the plan names it. A check that passed within 30 minutes may not pass within one. A longer one costs a run that was not needed.
- **`uses_git` counts, and with it the commit** that the clean copy is at. Such a check can ask for the commit's name, its message and its history. For a merge result that is the commit of the merge that womm made, not that of the branch.
- **How far its history goes counts with it,** as [said below](#how-far-the-history-goes).
- **A commit for a check without `uses_git` is refused,** and not ignored. Hashing it would run every check again after each commit, and leaving it out in silence would hide that the caller has mixed something up. The other way round, `uses_git` without a full commit is refused too. That is why both are fields: with the commit alone, a forgotten one would look like a check that does not use git.
- **Each needed check counts with its name and its fingerprint.** So a change in the files of a check reaches all that need it, directly or through others. The order in `needs` does not count, because all of them have ended before the check starts.
- **`before` and `after` count in their order,** because a command can rely on the one before it. `after` runs when the check has ended, but the plan names it.
- **The names of the ports count, and not their order or their numbers.** Each name becomes a variable of its own, so the order cannot be seen. The numbers differ in every run.
- **The setup counts with its fingerprint. A project without one says so,** with `NoSetup`. A no is hashed for it, which is shorter than a yes with a fingerprint, so no setup can give the same. The zero value of `CheckSetup` is neither and is refused, as is a setup without a fingerprint. The hash of this part is never the setup fingerprint itself.

## What does not count

None of these has a place in the input. A test holds the whole list of what has one.

- **The name of the check.** The plan does not list it. No command is told it, so two checks that are equal in everything above do the same thing, and a check that is only renamed can keep its result. Two checks of a project therefore share a fingerprint only when all of that is equal, and are then the same check under two names. The name is in the record for people to read, and never used to find a pass, as said below.
- **`advisory`,** as the plan says. The result of a check is the same either way.
- **`env.inherit_untracked`, the repository's name and location, and the bytes of `womm.yml`,** as the plan says. `womm.yml` counts as a file only for a check that lists it by name.
- **`max_age` and `parallel`.** The age of a pass is looked at when it is used. How many checks run at once can matter to a check that disturbs another one, but the plan does not list it.
- **The variables that womm always passes, and the `umask`.** They are `PATH`, `HOME`, `USER`, `SHELL`, `TERM`, `TMPDIR`, `LANG`, those that start with `LC_`, and womm's own, such as `WOMM_ROOT`, the run id and the port numbers. The setup note says the same for a setup. A check can depend on them all the same: another `LC_ALL` can change the order in which `sort` puts lines, and a pass from before is still used.

A setting that is added to a check or to the top of the config makes a test fail until somebody decides whether it counts.

## What is refused

As in the setup note, each of these is a mistake of the caller and gives an `*InputError` and no fingerprint: no command, a timeout that is not above zero, an empty `before` or `after` command, a need or a port without a name or given twice, a need without a fingerprint, files that were never gathered, and nothing said about the setup. What the shared parts refuse for a setup they refuse for a check.

## The format version

The rule is to raise it when the same input gives other bytes, or when something that did not count has to count.

- **It stayed 2 with the first fingerprint of a check.** Every setup had the fingerprint that it had before, and no fingerprint of a check had ever been made.
- **Version 3, of 1 January 2027,** is there because how far the history goes [has to count](#how-far-the-history-goes). Every pass from before was made without that, and none is found any more. The setup caches go too, which costs each project one setup.

Tests hold the fingerprints of three fixed checks, as for setups.

## What the pull requests that follow owe

- **The store keys a pass by the fingerprint alone.** Two checks with one fingerprint are the same check under two names, because everything that their commands see and that counts is equal. So one may use the pass of the other, and a check that is about to run deletes the pass of its fingerprint, whatever name saved it, as section 8 of the plan says. With the name in the key there would be a false pass: `a` passes, is renamed to `b`, runs and fails, and only the pass of `b` is deleted. Renamed back to `a`, it would find its old pass.
- **A record must say whether the check passed.** The plan records the result of an advisory check whatever its exit code, and `advisory` is not in the fingerprint. So once a check is no longer advisory, or when a blocking check is equal to an advisory one in everything that counts, the store finds the failed result under the right fingerprint. It must never count as a pass.
- **A reader refuses a record in which any of the eight fingerprints is zero,** and reads each record into a new variable. The setup note says why.

## What no fingerprint covers

These three were open until 1 January 2027, when the maintainer decided them. Each was a way to a reused pass that should not be.

- **A shallow clone counts now,** as the [next part](#how-far-the-history-goes) says.
- **Git settings that are in no commit** are a known limit, also those in the project's `.git`. They can be in the project's own `.git/config` and `.git/info/attributes`, of which the clean copy gets what decides how files are written, or in the user's git config, aliases included. What they do to a listed file on the disk counts, as said above. The settings themselves do not. So a check that calls git can get another answer after one of them has changed, and its old pass stays. `git diff --check HEAD~1` passed while `core.whitespace` in `~/.gitconfig` allowed spaces at the end of a line, and failed without it under the same fingerprint.
- **Settings of tools below `HOME`,** such as `~/.npmrc`, are a known limit too. The commands get the real `HOME`, and nothing below it counts.

The [README](../../README.md#known-limits) tells users about the two limits and what to do: a `versions` command that prints the setting makes it count, because its output does.

## How far the history goes

Added on 1 January 2027, with format version 3. The commit of a check with `uses_git` does not fix how much of its history git shows. In a clone made with `--depth 1`, `git rev-list --count HEAD` gave 1, and after `git fetch --unshallow` it gave 3 at the same commit.

- **The `shallow` file of the clean copy counts for a check with `uses_git`.** It lists the commits at which git ends the history. It is the one that the check's own git goes by, and womm takes it as it was right after the checkout. The project's file is read only once, to make the copy. So a project that is deepened at any later moment changes neither what the check sees nor its fingerprint. The next run copies the new file, and the check runs again.
- **The order of the lines does not count,** since it means nothing to git.
- **No file and an empty file differ.** All of the history is there in both cases, but with an empty one `git rev-parse --is-shallow-repository` answers `true`.
- **The whole file counts,** also lines that only another branch needs. Fetching another branch with `--depth` can therefore run such a check again when nothing has changed for it. To leave those lines out womm would have to walk the history.
- **For a check without `uses_git` it is refused,** as the commit is. A check that needs one with `uses_git` runs again with it, because the fingerprint of the other is in its own.
- **The fingerprint of a setup, and so the key of its cache, does not have it.** A setup can ask git about the history. But the commit itself is not in that fingerprint either, as the note on the [setup fingerprint](2026-12-29-setup-fingerprint.md#what-is-not-noticed) says, and a new commit changes the history more often than a deeper clone does. With the one and not the other the limit would stay.

**Other ways to another answer for the same commit,** looked at on the same day with git 2.43:

- **A partial clone, made with `--filter`, is still open.** Git leaves old files out of such a clone and fetches them when somebody asks. The clean copy has no remote, so a check cannot fetch them there, but it finds them once the project has. `! git log -p 2>/dev/null | grep -q SECRET` passed in a clone with `--filter=blob:none`, because `git log` broke off. After `git log -p` in the project it failed, with the same commit and the same fingerprint. It fails from the start in a whole clone, so the first pass was wrong already.
- **Grafts, replaced objects, notes, tags and other references of the project** do not reach the clean copy. It starts with HEAD and nothing else. `git describe --tags` finds no tag there, and a history that the project cuts short with a replacement or a graft is whole.
- **The project's objects can be seen,** because the clean copy borrows them. So the short form of a hash can get longer as the project grows: `git rev-parse --short HEAD` gave 7 characters, and 9 after 70,000 more objects. `git rev-list --alternate-refs` shows the project's branches, and `git cat-file -e` finds a commit that is not in the history of HEAD. The plan says that a check should use only HEAD and its history.

## A setup without `setup.files`

Added on 30 December 2026. The config asks for `setup.files` only where there is a `setup.cache`. **Where it is missing, setup counts as if it were `["**"]`,** which is every file but `womm.yml`. This is a reading of the plan, whose trade-off about both lists says "The default (all files) is safe".

- **Without it there could be a false pass.** Say setup runs `npm ci` and a check lists only `src`. After a change of `package-lock.json` alone, neither would have another fingerprint, and the check would not run with the new packages.
- **The price:** any change of any file runs every check of such a project again, also a check that lists its own `files`, until the project lists `setup.files`. `womm init` should advise that.
- **To make no fingerprint** would be as safe, but such a project could never keep a pass.
- **Nothing changes for the setup cache,** which has to have `setup.files`. A project without a `setup` has none, as before.

**A list that only excludes, such as `['!a']`, is a mistake,** also without a `setup.cache`. The config refuses it as it does for a check, and says to put `"**"` in front. To take it for every file but `a` would mean another thing than the same list in a check. An empty list is still accepted without a cache, and counts like none at all, which is every file.
