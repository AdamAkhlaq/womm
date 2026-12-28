# Reading the logs of a run

28 December 2026

These choices add to sections 5, 7 and 9 of the [build plan](../plan.md) and to the note on [the logs of a run](2026-12-28-run-logs.md). None of them changes a decision in the plan. The code is `internal/runlog`.

## Finding a log

- **Readers take no lock,** so another run may be removing the logs they look at. Once the run's folder is gone the answer is `RemovedError`. While it is there, a log that is missing gives `NoLogError`, which names the logs that are left. From the folder alone, a log that was just removed looks the same as one of a command that never started, so its message gives both reasons. A log that is already open can be read to its end.
- **The order** is `versions`, `setup`, `before`, the checks by name, `after`. The order of the checks in `womm.yml` is not known from the files. A caller that knows it can sort the checks itself.
- **Anything in a run's folder that is not a log file of womm's is ignored:** other names, folders, named pipes, and links, which are never followed.
- **`Open` gives the bytes as they are,** colours and other escape sequences included, because that is what a full log is for. What to do when the output of `womm logs` is not a terminal is for that command to decide.

## The last lines

- **One view:** `Open` and `Tail` both stop at the size the log had when it was opened. The lines and the total of an excerpt come from the same bytes, so "last 40 of 812 lines" is right even while the log grows.
- **A log that is emptied meanwhile,** as a command can do to its own, gives what can still be read. The total then counts the lines that were read and those that came before them.
- **Speed:** the first pass only looks for line breaks, and the second interprets only the last lines. Measured once on the Linux development machine without the race detector, that was about 2.4 GB/s for lines of 55 bytes. A log that is all one line is interpreted whole, at about 90 MB/s, or 11 seconds for 1 GB.
- **Memory:** an excerpt has at most 1,000 lines of at most 1,000 characters, so its text takes at most 4 MB whatever the log holds. Beside that there are only buffers of a fixed size, and lines that were read and dropped until Go frees them. The bound also holds if the log is rewritten between the two passes. The tests stop themselves above 512 MB, so a fault here fails them and does not exhaust the machine.

## What a line is

- **It ends at `\n`.** What follows the last one is a line only if something of it can be shown. Often it is just a code that resets the colour.
- **A carriage return** starts the line again, so a progress bar shows its last state. The old text goes only when new text follows, so a line that ends in `\r\n` is shown as usual.
- **Escape sequences are removed whole,** in their 7-bit and 8-bit forms: control sequences, strings such as titles and links, and short ones. The text of a link stays. A broken or unended sequence ends at the first character that cannot belong to it, and always at the end of the line.
- **Other control characters are removed,** apart from the tab. So are Unicode's format characters and its line and paragraph separators. The format characters can reverse the direction of text or hide in the middle of a word, so an excerpt could read differently from what it holds. The price is that a few emoji fall into their parts and some scripts join their letters differently. The full log has everything.
- **Bytes that are not UTF-8** become U+FFFD, one for each byte.
- **A line longer than 1,000 characters** keeps its start and is shown with ` [N more characters]`.

## For the pull requests that follow

- **An excerpt may hold secrets.** They are to be removed from the lines of the excerpt and not from the raw bytes, where an escape sequence can split a value so that no search finds it. `Tail` therefore offers no raw lines.
- **Whoever removes them** must bring each value into the same form as a line first, or one with a character that is not shown here is missed. A value of several lines must be looked for line by line, because it can start above the excerpt. Where `Omitted` is not 0, the end of the text can be the start of a value, and must be removed too.
