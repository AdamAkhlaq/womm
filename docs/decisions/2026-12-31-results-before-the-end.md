# Results before the end of a run

31 December 2026

These choices follow the note on [live lines](2026-12-31-live-lines.md). None of them changes a decision in the [build plan](../plan.md), and nothing that womm prints is different. They prepare for marking a commit, which has to happen while the run still holds its lock, and which can take a minute or more. The user should see how the checks went before that, and not after it.

- **The line for every command, and what explains a failure, are printed as soon as no command runs any more.** The lock is still held then, and signals are still caught. The warnings, the verdict and the word on the clean copy come at the end, as before, because they depend on what happens until then: giving up the lock can bring a warning, and a signal makes the run count as stopped.
- **Nothing waits for them to be printed.** They are printed beside the run, like the live lines. If a terminal or a reader takes nothing, womm still gives up the lock, and a signal then ends it at once.
- **They are written in one piece.** The message that womm is stopping can now come while they are printed. It then stands before or after them.
- **If both streams lead to the same place,** as in `womm 2>&1 | less`, both go through one lock in womm. The system keeps two writes apart only if they are short: while a long one waits for room in a full pipe, another can come in the middle of it. If they lead to two places, each has a lock of its own, so that one that nobody reads does not hold up the other.
- **After a stop they wait until womm has said that it is stopping,** so that the user reads the two in that order, but not until the run has ended. If the user presses Ctrl-C a second time, that message can come after them, because it is about what happens then.
