# Setup fingerprint

29 December 2026

These choices add to section 8 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/fingerprint`, which makes the hash by which a setup cache will be found. It takes values and returns hashes, and reads nothing by itself. The fingerprint of a check will be made in the same way.

Every doubt is settled by the first principle, never a false pass. Two setups that could leave different files must not share a fingerprint, because the second would get the dependencies of the first. A fingerprint that changes too often only costs one more setup.

## How values become a hash

- **One text is built and then hashed with SHA-256.** It starts with the word `womm`, the pass format version and a label that says what kind of text it is. Every text in it has its length in front, and every list the number of its entries. All numbers take eight bytes. So the text can be read back in only one way: `["ab", "c"]` and `["a", "bc"]` differ, and so do an empty list and one with an empty entry.
- **Each part has a hash of its own,** and the setup fingerprint is the hash of the six labels and hashes. The record of a pass can then store each part, and `womm --dry-run` can say which one changed. No value has to be stored for that.
- **The parts** are the definition, the files, the versions, the machine type, the environment and the copied files. The label is part of the hash, so an empty list of files and an empty list of copied files have different hashes.

## What counts

- **Patterns count as text, in their order.** Another list in `setup.files` that selects the same files gives another fingerprint. That costs a cache. Comparing only what is selected would be right too, but a changed list is a changed setup to its reader, and the last pattern that matches decides, so the order has a meaning.
- **The entries of `setup.cache` count in the same way.** Their order decides what is saved, as in `['node_modules', '!node_modules/.cache']`, so a cache saved under one order may lack what the other one asks for.
- **`setup.timeout` does not count.** The plan does not name it. A command is not told its limit, and a setup that reached it has failed and is never saved. So the limit cannot change what a setup that passed has left.
- **Every selected file counts with its path, its mode and its object id,** in the order of the paths' bytes, whatever order the caller has. The mode tells an executable, a symbolic link and a submodule from an ordinary file, because each leaves something else in the clean copy.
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
- **No command, no machine type, an object id that is not a full one, a mode that git gives to no file, and an output that is not a SHA-256.**

## The type, and secrets

- **A `Fingerprint` is made by this package only.** Its bytes are not exported, and `Parse` accepts nothing but 64 lowercase hexadecimal characters. The zero value stands for none. Its text is `no fingerprint`, which `internal/setupcache` refuses as a key, and `Parse` refuses 64 zeros. `encoding/json` would write a `Fingerprint` as `{}`, so what is stored is its text.
- **No value of a variable and nothing about the content of a `copy` file is shown,** in an error or when somebody prints an input. Both are kept behind a pointer to a string, which `fmt` and `log/slog` do not follow. A `String` method would not be enough, because `fmt` does not call it on what lies in an unexported field, and a pointer to an array is followed for some verbs. A name with a `=` in it may hold a value, so the error does not repeat it.
- **A hash is not a secret kept safe.** Whoever can read the hash of a short value can guess the value. The plan stores hashes with the passes, in a folder that only the user can read.

## The format version

- **It is one number,** `formatVersion`, and part of every hash. Raising it changes every fingerprint, so no older cache or pass is used.
- **Raise it** when the same input gives other bytes, or when something that did not count has to count. Also raise it when older fingerprints must not match any more for another reason, for example because passes were recorded wrongly.
- **A test holds the fingerprints of three fixed inputs.** It fails when the bytes change, and says that the version has to be raised with the new values.

## What is not noticed

- **What `setup.files` does not list.** The plan names this as a known trade-off. A symbolic link is one case that is easy to miss: git stores only where it leads, so when a listed `requirements.txt` leads to `deps/requirements.txt`, a change of the second is not noticed unless it is listed too. The user documentation should say so.
- **Variables that womm always passes,** such as `PATH`, as the plan has it. A tool that they lead to belongs in `versions`.

## What the caller owes

- **The path of the clean copy is not in the fingerprint.** The plan keys a cache by both. A fingerprint always has 64 characters as text, so the SHA-256 of that text followed by the path is a key in which nothing can move from one to the other.
- **The files** are the entries of the snapshot's tree whose paths `pattern.List.Select` returns for `setup.files`, with `womm.yml` left out unless it is named, as for a check. When `Select` returns an error, there is no fingerprint.
- **The values of the variables** must be those that the commands received. `internal/runenv` holds them, kept apart as this package needs them, and has no method yet that returns them.
- **The content of the `copy` files** is what `copyfiles.Copy` returns. It should be hashed at once with `ContentOf` and then let go.
