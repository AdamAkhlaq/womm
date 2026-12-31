# Whether there is a terminal, and how wide it is

31 December 2026

These choices add to section 5 of the [build plan](../plan.md), where "a terminal shows one live line per running check". None of them changes a decision in it. They describe `internal/terminal`, which says whether a file is a terminal and how many columns it has. Nothing calls it yet.

- **One question to the kernel answers both.** womm asks for the size of the window (`TIOCGWINSZ`). Only a terminal has an answer. `/dev/null` and other devices, pipes, files and folders refuse it. `isatty` asks another question, but for these it comes to the same.
- **No new module.** `golang.org/x/term` does the same and more, and brings `golang.org/x/sys` with it. The standard library has the number of the request for Linux and for macOS, and the answer has the same form on both.
- **On macOS** the call goes to the kernel directly, as `syscall.Syscall` does there, and not through the system's own library. Apple promises only the library. The macOS job of CI runs the tests on a real terminal, so it would show if that ever stops working. womm would then find no terminal, and print whole lines.
- **A terminal that does not know its width** says 0, as some do over a serial line or in a container. womm then takes 80 columns.
- **`COLUMNS` is not read.** A shell sets it for itself and mostly does not pass it on, and it does not follow the window.
- **The width is asked for each time,** because the window can change during a run.
- **If womm cannot find out, there is no terminal.** That is the safe answer for live lines, which would spoil a file.
- **It is not for deciding whether a log has to be cleaned.** There the safe answer is the other one, so [`womm logs`](2026-12-29-womm-logs.md#what-is-written) goes on treating every character device as a terminal.
- **The tests make a terminal of their own.** On a machine that gives none they are skipped, and in CI they fail.
