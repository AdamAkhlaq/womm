# Results before the end of a run

31 December 2026

These choices follow the note on [live lines](2026-12-31-live-lines.md). None of them changes a decision in the [build plan](../plan.md), and nothing that womm prints is different. They prepare for marking a commit, which has to happen while the run still holds its lock, and which can take a minute or more. The user should see how the checks went before that, and not after it.

- **The line for every command, and what explains a failure, are printed as soon as no command runs any more.** The lock is still held then, and signals are still caught. The warnings, the verdict and the word on the clean copy come at the end, as before, because they depend on what happens until then: giving up the lock can bring a warning, and a signal makes the run count as stopped.
- **Nothing waits for them to be printed.** They are printed beside the run, like the live lines. If a terminal or a reader takes nothing, womm still gives up the lock, and a signal then ends it at once.
- **They are written in one piece.** The message that womm is stopping can now come while they are printed. It then stands before or after them.
- **One case is left in which it can stand in the middle, also of a line:** both streams lead to the same pipe, as in `womm 2>&1 | less`, whoever reads it is slow, the results are longer than the pipe holds (64 KiB on Linux), and the stop comes between the results and the end of the run. That moment is very short today. Marking a commit would make it long, so the pull request that follows this one closes the case.
- **After a stop they wait until the run has ended,** and with that until womm has said all that it says about stopping, so that the user reads them in that order. That is when they came before this change too.
