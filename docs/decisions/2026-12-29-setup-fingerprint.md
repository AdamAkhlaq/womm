# Setup fingerprint

29 December 2026. Format version 2 was added on 30 December, before any womm stored a fingerprint, and version 3 on 1 January 2027.

These choices add to section 8 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/fingerprint`, which makes the hash by which a setup cache is found. It takes values and returns hashes, and reads nothing by itself. The fingerprint of a check is made in the same way, and has [its own note](2026-12-30-check-fingerprint.md).

Every doubt is settled by the first principle, never a false pass. Two setups that could leave different files must not share a fingerprint, because the second would get the dependencies of the first. A fingerprint that changes too often only costs one more setup.

## How values become a hash

- **One text is built and then hashed with SHA-256.** It starts with the word `womm`, the pass format version and a label that says what kind of text it is. Every text in it has its length in front, and every list the number of its entries. All numbers take eight bytes. So the text can be read back in only one way: `["ab", "c"]` and `["a", "bc"]` differ, and so do an empty list and one with an empty entry.
- **Each part has a hash of its own,** and the setup fingerprint is the hash of the six labels and hashes. The record of a pass can then store each part, and `womm --dry-run` can say which one changed. No value has to be stored for that.
- **The parts** are the definition, the files, the versions, the machine type, the environment and the copied files. The label is part of the hash, so an empty list of files and an empty list of copied files have different hashes.

## The format, version 3

A number is eight bytes, the highest first. A text is its length in bytes as a number, and then its bytes. A list is the number of its entries as a number, and then the entries. A yes is the number 1 and a no the number 0. Nothing else stands between fields.

Everything that is hashed starts with the text `womm`, the number 3, which is the format version, and its label as a text. Then come the fields, in this order:

| What | Label | Fields |
| --- | --- | --- |
| Definition | `setup definition` | `setup.run` as a text, the list of `setup.files` as texts, the list of `setup.cache` as texts |
| Files | `files` | A list. For each file: its path, its mode as six digits such as `100644`, `sha1` or `sha256`, its object id, what it is in the clean copy, which is `file`, `executable` or `link`, and the hash of its content there. The last two are the empty text for a submodule. All six are texts |
| Versions | `versions` | A list. For each command: the command and the SHA-256 of its output, both as texts |
| Machine type | `machine` | The operating system and the processor type, both as texts |
| Environment | `environment` | A list for `env.set` and then one for `env.inherit`. For each variable: its name as a text, whether it is set as a yes or a no, and if it is set, its value as a text. Nothing follows a no |
| Copied files | `copied files` | A list. For each file: its path as a text, the SHA-256 of its content as a text, and whether it is executable as a yes or a no |
| Setup fingerprint | `setup` | For each of the six parts above, in that order: its name and its hash, both as texts. The names are `definition`, `files`, `versions`, `machine`, `environment` and `copied files` |
| Key of a setup cache | `setup cache` | The setup fingerprint and the path of the clean copy, both as texts |

- **Hashes that womm was given as characters stay so:** an object id and the hash of a file's content in the clean copy are each a text of 40 or 64 lowercase hexadecimal characters, and the hash of an output is one of 64. The hashes that this package makes, which are those of the content of a `copy` file, of the parts and of the setup, are texts of the 32 bytes themselves.
- **The definition has two labels.** It is hashed under `setup definition`, because a check has a definition of another form, and the setup fingerprint calls it `definition`. The other five have the same label in both places.
- **The order:** files, copied files and the variables of each list are sorted by the bytes of their path or name. All other lists stay as they are given.

## What counts

- **Patterns count as text, in their order.** Another list in `setup.files` that selects the same files gives another fingerprint. That costs a cache. Comparing only what is selected would be right too, but a changed list is a changed setup to its reader, and the last pattern that matches decides, so the order has a meaning.
- **The entries of `setup.cache` count in the same way.** Their order decides what is saved, as in `['node_modules', '!node_modules/.cache']`, so a cache saved under one order may lack what the other one asks for.
- **`setup.timeout` does not count.** The plan does not name it. A command is not told its limit, and a setup that reached it has failed and is never saved. So the limit cannot change what a setup that passed has left.
- **Every selected file counts with its path, its mode, its object id, and its kind and its content in the clean copy,** in the order of the paths' bytes, whatever order the caller has. The mode tells an executable, a symbolic link and a submodule from an ordinary file in the commit, where setup can ask git for it. It does not always tell what is on the disk.
- **The kind in the clean copy counts because it can be another one than the mode says.** With `core.symlinks=false`, which can be in the git config of the user alone, git writes for a link a file that holds the text of the link. Setup then reads that text and not what the link leads to, and neither the mode nor the hash of the content would show it. `file`, `executable` and `link` are the kinds, and a file is an `executable` if its owner may run it.
  - **womm writes these kinds and no others:** for a link a `link`, or a `file` where git makes no links, and for a file or a program a `file` or an `executable`. On a disk that has the bit for programs, that kind is the one of the mode, and `Create` refuses any other. On a disk without it, every file can look like a program, or none, also one that stands for a link. Any other pair is refused, such as a `link` for a file.
  - **A cache is still used on such a machine.** To make no fingerprint when kind and mode differ would cost its user every cache for good.
- **The content in the clean copy counts because git can write other bytes than it stores.** Line endings, `ident`, an encoding or a filter do that, and the setting for it need not be in a listed file, or in the commit at all: `core.autocrlf` is in the git config of the project or of the user. Without this content, setup would read other bytes under the same fingerprint, and a cache made from the old ones would be restored. The check of the tracked files after a restore would not notice, because it does not look at what setup made.
  - **It is git's hash of the bytes on the disk,** made like an object id and of the same kind, so for a file that git does not convert the two are equal. For a symbolic link it is the hash of the text that the link holds. The file that the link leads to counts only if it is listed itself. A submodule has none, because its folder is empty in the clean copy, and its commit is its object id. No run gets that far today: `Choose` refuses every commit with a submodule. The format has a place for one all the same, so that it need not change should womm ever accept them, and until then nothing is hashed by mistake as if it were a file.
  - **SHA-1 is enough here,** where the project uses it. This hash is there to notice another conversion, not an attack, and whoever can choose the content of a listed file can already choose what setup installs. The object ids beside it are SHA-1 as well.
  - **The object id stays beside it.** Setup can ask git for a file as the commit stores it, for example with `git show HEAD:package-lock.json`, and the content on the disk does not always tell that: a filter can make the same bytes of two objects.
- **The kind of object id counts too.** git names a file by SHA-1 or SHA-256. The two have different lengths, so the package takes the kind from the length and nobody has to pass it, and it writes the name of the kind before the id. Should git ever get another hash of the same length, its kind has to be passed in.
- **`versions` commands count with their text and the SHA-256 of their output,** in the order of the config. The same outputs in another order give another fingerprint, which is safe.
- **A variable that is empty differs from one that is not set,** because `${NAME-default}` in a shell tells them apart. `env.set` and `env.inherit` are separate lists, so moving a variable from one to the other changes the fingerprint even if its value stays the same. That is not needed, and safe.
- **A `copy` file counts with its path, the SHA-256 of its content and whether it is executable.** A setup that calls a copied script can fail or do something else once the script cannot be run.
- **Names count byte by byte.** `A.lock` and `a.lock` are two files, and so are two Unicode forms of one name. Some disks take them for one, but others do not, and treating them as one could hide a change.
- **`env.inherit_untracked` has no place in the input,** as the plan says. A setting that is added to `setup` or `env` in the config later makes a test fail until somebody decides whether it counts.

## What is refused

Each of these is a mistake of the caller. No fingerprint is made, and the error is an `*InputError`, because a hash of an input that lacks something could be that of another setup.

- **A `copy` file whose content was not read,** and a variable of which nobody said whether it is set. Both have types whose zero value means that it was forgotten. So reading a file is the caller's work, and so is its error.
- **A path or a name that is empty or given twice** in a list where each must be there once.
- **Patterns in `setup.files` without any file, and files without a pattern.** Files that were never gathered would look like files that never change.
- **A file or a link without the hash of its content in the clean copy,** or with one that is not a full hash, is all zeros or is of another kind than the object id. An empty one is never hashed as if it were a content. A submodule with such a hash is refused too, because then the caller has mixed something up.
- **A kind that is missing, unknown or never written for the mode,** and a submodule with one.
- **Object ids of both kinds in one input.** One repository has only one kind.
- **No command, no machine type, an object id that is not a full one, a mode that git gives to no file, and an output that is not a SHA-256.**

## The type, and secrets

- **A `Fingerprint` is made by this package only.** Its bytes are not exported, and `Parse` accepts nothing but 64 lowercase hexadecimal characters. The zero value stands for none. Its text is `no fingerprint`, which `internal/setupcache` refuses as a key, and `Parse` refuses 64 zeros.
- **In JSON a `Fingerprint` is its text.** Writing the zero value is an error, and reading does what `Parse` does. Without that, `encoding/json` would write `{}` and read it back as zeros, and two such records would look equal. One case stays open: for `null` and for a missing field, `encoding/json` calls nothing and leaves the zero value without an error. So whatever reads a record in milestone 3 must refuse it when `IsZero` is true for any of its fingerprints. It must also read each record into a new variable, because `null` or a missing field leaves a fingerprint that is already there as it was, and `IsZero` cannot notice that.
- **No value of a variable and nothing about the content of a `copy` file is shown,** in an error or when somebody prints an input. Both are kept behind a pointer to a string, which `fmt` and `log/slog` do not follow. A `String` method would not be enough, because `fmt` does not call it on what lies in an unexported field, and a pointer to an array is followed for some verbs. A name with a `=` in it may hold a value, so the error does not repeat it.
- **A hash is not a secret kept safe.** Whoever can read the hash of a short value can guess the value. The plan stores hashes with the passes, in a folder that only the user can read.

## The format version

- **It is one number,** `formatVersion`, and part of every hash. Raising it changes every fingerprint, so no older cache or pass is used.
- **A fingerprint does not say which version made it.** It is a hash and looks the same in every version. It need not be told apart, because fingerprints are only ever compared with new ones, and the version is in what is hashed. So one of version 1 equals none of version 2. An old setup cache is under a key that womm does not ask for any more. It is not found, and goes when newer caches of the working folder take its place. Nothing stores a fingerprint of version 1, because no womm has made a cache or a pass with it.
- **Version 2** added the kind and the content of each file in the clean copy.
- **Version 3** added to a check with `uses_git` [how far the history goes](2026-12-30-check-fingerprint.md#how-far-the-history-goes). A setup has the same fields as before, and another fingerprint only because of the number.
- **Raise it** when the same input gives other bytes, or when something that did not count has to count. Also raise it when older fingerprints must not match any more for another reason, for example because passes were recorded wrongly.
- **Tests hold the fingerprints of four fixed inputs and one key of a cache.** They fail when the bytes change, and the first says that the version has to be raised with the new values.

## What is not noticed

- **What `setup.files` does not list.** The plan names this as a known trade-off. A symbolic link is one case that is easy to miss: git stores only where it leads, so when a listed `requirements.txt` leads to `deps/requirements.txt`, a change of the second is not noticed unless it is listed too. The user documentation should say so.
- **The permissions of the files in the clean copy, but for the bit that lets the owner run one.** The `umask` of the user decides the rest, for example whether a group may read a file, and it need not be the same in the next run. No commit says anything about them. Their times do not count either: every checkout gives them new ones.
- **That the disk of the clean copy has no bit for programs,** where a `copy` file is concerned. Whether one can be run is taken from the working folder. The caches lie beside the clean copies in womm's folder, so they do not move to another disk without each other.
- **Files below `HOME`,** such as `~/.npmrc`, `~/.gitconfig` or the cache of a package manager. The commands get the real `HOME`, and womm does not know which of its files a tool reads. A setting that matters belongs in `env` or in a listed file.
- **The commit itself.** Setup can ask git for the name of the commit, its date or its history, or for files that are not listed. If all of that counted, every commit would need its own setup and no cache would ever be used twice. So it does not count either how much of the history a shallow clone has.
- **Variables that womm always passes,** as the plan has it. A tool that `PATH` leads to belongs in `versions`. womm's own are among them: `WOMM_RUN_ID`, `WOMM_ROOT` and the port numbers in `WOMM_PORT_<NAME>`, of which the names do not count either. So when setup writes a port number or the run id into a folder that is cached, a later run gets the old one back. `WOMM_ROOT` is safe, because the key of the cache covers it. The user documentation should say so.

## What the caller owes

- **The key of a cache comes from `Setup.CacheKey`** and is never put together by hand. The plan keys a cache by the fingerprint and the path of the clean copy, and the method joins them. It refuses a setup without a fingerprint, because hashing the text of the zero value with a path would give a key in the right form that every setup at that path shares. It also refuses a path that is not absolute or not in its simplest form. The path must be the same text that `setupcache.Options.Copy` gets.
- **The files** are the entries of the snapshot's tree whose paths `pattern.List.Select` returns for `setup.files`, with `womm.yml` left out unless it is named, as for a check. The kind and the content of each come from the clean copy that setup is about to run in, and not from the working folder. `cleancopy.Copy.Written` returns them. A path that the clean copy does not know is an error, never an empty field. When `Select` returns an error, there is no fingerprint.
- **The values of the variables** must be those that the commands received. `runenv.Environment.Counted` returns them, kept apart as this package needs them.
- **The content of the `copy` files** is what `copyfiles.Copy` returns. It should be hashed at once with `ContentOf` and then let go.

## A setup without a cache

The fingerprint of every check covers that of the setup, so a setup without `setup.cache` needs one too. The note on the [fingerprint of a check](2026-12-30-check-fingerprint.md#a-setup-without-setupfiles) says what it gets if it has no `setup.files`. One that selects nothing or has an entry that matches no file [ends the run](2026-12-29-what-a-run-tests.md#a-list-that-matches-nothing).
