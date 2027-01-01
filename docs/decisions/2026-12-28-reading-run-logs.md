# Reading the logs of a run

28 December 2026

These choices add to sections 5, 7 and 9 of the [build plan](../plan.md) and to the note on [the logs of a run](2026-12-28-run-logs.md). None of them changes a decision in the plan. The code is `internal/runlog`.

## Finding a log

- **Readers take no lock,** so another run may be removing the logs they look at. Once the run's folder is gone the answer is `RemovedError`. While it is there, a log that is missing gives `NoLogError`, which names the logs that are left. From the folder alone, a log that was just removed looks the same as one of a command that never started, so its message gives both reasons. A log that is already open can be read to its end. A log that a command makes just while it is looked up is found.
- **The order** is `versions`, `setup`, `before`, the checks by name, `after`. The order of the checks in `womm.yml` is not known from the files. A caller that knows it can sort the checks itself.
- **Anything in a run's folder that is not a log file of womm's is ignored:** other names, folders, named pipes, and links, which are never followed.
- **`Open` gives the bytes as they are,** colours and other escape sequences included, because that is what a full log is for. What to do when the output of `womm logs` is not a terminal is for that command to decide.

## The last lines

- **One view:** `Open` and `Tail` both stop at the size the log had when it was opened. The lines and the total of an excerpt come from the same bytes, so "last 40 of 812 lines" is right even while the log grows.
- **A log that is emptied meanwhile,** as a command can do to its own, gives what can still be read. The total then counts the lines that were read and those that came before them.
- **Speed:** the first pass only looks for line breaks, and the second interprets only the last lines. Measured once on the Linux development machine without the race detector, the last 40 lines took about 7 GB/s, both for lines of 55 bytes and for a log of nothing but line breaks. The last 1,000 lines of 55 bytes took about 2 GB/s. A log that is all one line is interpreted whole, at about 90 MB/s, or 11 seconds for 1 GB. That is accepted, because such a log is rare.
- **Memory:** an excerpt has at most 1,000 lines of at most 1,000 characters, so its text takes at most 4 MB whatever the log holds. Beside that there are only buffers of a fixed size, and lines that were read and dropped until Go frees them. The bound also holds if the log is rewritten between the two passes. The tests stop themselves above 512 MB, so a fault here fails them and does not exhaust the machine. That watch sees only the memory that Go manages, stops all tests of the package at once and skips their cleaning up, so their temporary folders stay behind.

## What a line is

- **It ends at `\n`.** What follows the last one is a line only if something of it can be shown. Often it is just a code that resets the colour.
- **A carriage return** starts the line again, so a progress bar shows its last state. The old text goes only when new text follows, so a line that ends in `\r\n` is shown as usual. It follows that a progress line which is only cleared stays: `100% old\r\x1b[2K` shows `100% old`, where a terminal shows nothing.
- **Escape sequences are removed whole:** control sequences, strings such as titles and links, and short ones. That holds for those that start with the escape character and for those that start with one of the characters U+0080 to U+009F, encoded as UTF-8. The same values as single bytes are not UTF-8, so `\x9b31mred` becomes U+FFFD and `31mred`, and a title that starts with the byte `\x9d` can be read. That is untidy and does nothing to a terminal. The text of a link stays. A broken or unended sequence ends at the first character that cannot belong to it, and always at the end of the line.
- **Other control characters are removed,** apart from the tab. So are Unicode's format characters and its line and paragraph separators. The format characters can reverse the direction of text or hide in the middle of a word, so an excerpt could read differently from what it holds. The price is that a few emoji fall into their parts and some scripts join their letters differently. The full log has everything.
- **Some invisible characters stay,** because Unicode does not class them as format characters: variation selectors, U+034F, U+115F, U+180B, U+2800, U+3164, U+FFA0 and code points that are not assigned. They cannot drive a terminal, but they can hide inside a word. Up to 1,000 combining marks on one character stay too, and may overlap the lines around it.
- **Bytes that are not UTF-8** become U+FFFD, one for each byte.
- **A line longer than 1,000 characters** keeps its start and is shown with ` [N more characters]`. A line of the log can end in the same words. Code can tell the two apart by `Omitted`, but a reader cannot, so whatever prints an excerpt should set the mark apart in a way of its own.

## The raw end, for the pull request comment

Added on 31 December 2026. `RawEnd` gives the comment its output, as the [note on its text](2026-12-31-comment-text.md) asks for.

- **Whole lines from the end,** with at most 1,048,576 characters together. That is as much as `internal/clean` searches for secrets. With one character more, the comment would leave out all of it. A test holds the two limits together. It gives what is returned here to `comment.Text`, and only that test imports the package, not the code. Characters are counted as there: each byte that is not UTF-8 is one.
- **It says if the log has more before them.** If the last line alone is longer than the limit, there is no output, but the log has more. The comment can then say that the last line is too long to be read. An empty log has no output either, and nothing before it.
- **Only `\n` ends a line.** A progress bar that writes nothing but carriage returns is one line, and can be too long.
- **A log that is not there** gives `NoLogError` or `RemovedError`, as for the other readers. That also holds for a reused check, and for a link, a folder or a named pipe in the place of the log. The caller then tells the comment that there is no output. Every other error means that the log could not be read, and must not be shown as an empty one.
- **A log that gets shorter while it is read is an error.** `Tail` shows what is left of it, but here a part could pass for the end. What is added meanwhile is not looked at. A log that is emptied and written again to at least its old size in that short time is not noticed.
- **It never reads more than 4 MiB and one byte,** however long the log is, and keeps only what it returns.
- **Nothing is cleaned.** The bytes may hold secrets and escape sequences. They may only be shown through `comment.Text`, which cleans them as a whole, or saved after `internal/run` has [cleaned them in the same way](2027-01-01-output-of-advisory-checks.md#how-it-is-cleaned). `womm logs` keeps its own way.

## For the pull requests that follow

- **An excerpt may hold secrets,** and neither view of a log is enough to find them. In the raw bytes an escape sequence can split a value. In the cleaned lines a sequence that is broken or unended, just before a value, takes the start of the value with it: `\x1bsupersecret1` and `\x1b[1;2supersecret1` both leave `upersecret1`, which a search for the value misses. Output of several programs at once, or a program killed in the middle of a sequence, can cause that.
- **Three cures are possible.** The pull request that removes secrets was to choose one. It took a fourth, which the note on [cleaning output](2026-12-30-cleaning-output.md#how-a-secret-is-found) describes: `internal/clean` searches the raw bytes. So the two points after these three are only for a search in the lines of an `Excerpt`, which nothing does.
  - Look in the cleaned lines for each value without its first characters too. This is simple, but a sequence can swallow more characters than are allowed for, and shorter pieces match ordinary text more often.
  - Remove secrets inside this package, from the raw bytes and the cleaned text of each line. This misses the least, but the package must then be given the values, and the results of the two searches have to be brought together, also for lines that are cut.
  - Let a broken sequence leave a visible mark and swallow nothing. The lines then hold every character of a value, but show remains of sequences. `\x1bs` is a valid short sequence by its form, so short ones would have to be limited to a list of known ones, and `\x1b[1;2s` likewise.
- **Each value must be brought into the same form as a line** before it is looked for, or one with a character that is not shown here is missed. The function for that must come from this package, so that the rules are not copied. It does not exist, because the search in the raw bytes does not need it.
- **Remove secrets from `Line.Text`,** never from what `Line.String` returns. A value of several lines must be looked for line by line, because it can start above the excerpt. Where `Omitted` is not 0, the end of the text can be the start of a value, and must be removed too.
