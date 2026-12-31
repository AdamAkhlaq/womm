# The live lines of a run

31 December 2026

These choices add to section 5 of the [build plan](../plan.md), where "a terminal shows one live line per running check with its elapsed time". None of them changes a decision in it.

- **A live line stands for a command that is running,** so setup and the other commands have one as well. It takes the place of the line that says that the command started. When the command is over, its line is printed as before and stays.
- **Live lines are only drawn on standard output that is a terminal.** Everywhere else womm prints a line when a command starts and one when it is over. With `--json` there are never live lines: standard output is for the object, and what goes to standard error is mostly kept in a file.
- **`TERM=dumb` means no live lines,** because such a terminal cannot move its cursor back up. The same holds if `TERM` is empty or not set, since then nothing says that it can.
- **womm asks for the size of the window before it draws.** If standard output is no terminal any more, live lines end for the rest of the run, and womm says in whole lines what is running.
- **The smallest window is 30 columns and 3 rows.** In a smaller one whole lines take over in the same way, also for the rest of the run. Changing back and forth would print the same start several times.
- **A line never wraps,** or womm would not find the way back to its start. It is cut before the last column. A long name is shortened first, so that the time is still there. What womm draws has only plain ASCII characters, which take one column each. Should anything else ever get in, it is drawn as a question mark.
- **There are never more lines than the window has rows.** The rest are counted in one line, as in "and 3 more". womm cannot take away a line that has left the window.
- **One place writes to the terminal during a run.** Anything else that is printed, on standard output or on standard error, first takes the live lines away, then writes, and then has them drawn again below. That holds under one lock, so a warning is never torn.
- **No setting of the terminal is changed, and the cursor is not hidden.** Between two writes the cursor is always at the start of the line below. If womm is ended at once, by a signal or by a panic, there is nothing to put right. The last live lines may then stay to be read.
- **womm looks four times a second** and only writes if a line says something else, which is once a second for most.
- **A window that is made narrower during a run** can leave part of an old live line behind. Some terminals then wrap the lines that are already there, and others cut them, and womm cannot ask which. It takes away as many lines as it drew, and never more, so that it does not remove a result.
- **A key that is pressed during a run,** such as Enter, is shown by the terminal itself and can leave a line behind in the same way. Preventing it would mean changing the terminal's settings.
