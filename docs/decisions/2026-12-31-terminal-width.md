# Whether there is a terminal, and how large it is

31 December 2026

These choices add to section 5 of the [build plan](../plan.md), where "a terminal shows one live line per running check". None of them changes a decision in it. They describe `internal/terminal`, which says whether a file is a terminal and how many columns and rows it has. The [live lines](2026-12-31-live-lines.md) of a run use it.

- **One question to the kernel answers both.** womm asks for the size of the window (`TIOCGWINSZ`). Only a terminal has an answer. `/dev/null` and other devices, pipes, files and folders refuse it. `isatty` asks another question, but for these it comes to the same.
- **No new module.** `golang.org/x/term` does the same and more, and brings `golang.org/x/sys` with it. The standard library has the number of the request for Linux and for macOS, and the answer has the same form on both.
- **On macOS** the call goes to the kernel directly, as `syscall.Syscall` does there, and not through the system's own library. Apple promises only the library. The macOS jobs of CI run the tests on a real terminal, so they would show if that ever stops working. womm would then find no terminal, and print whole lines.
- **A terminal that does not know its size** says 0, as some do over a serial line or in a container. womm then takes 80 columns and 24 rows.
- **`COLUMNS` and `LINES` are not read.** A shell sets them for itself and mostly does not pass them on, and they do not follow the window.
- **The size is asked for each time,** because the window can change during a run.
- **If womm cannot find out, there is no terminal.** That is the safe answer for live lines, which would spoil a file.
- **It is not for deciding whether a log has to be cleaned.** There the safe answer is the other one, so [`womm logs`](2026-12-29-womm-logs.md#what-is-written) goes on treating every character device as a terminal.
- **The tests make a terminal of their own.** On a machine that gives none they are skipped, and in CI they fail.
