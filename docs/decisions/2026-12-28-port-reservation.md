# Port reservation

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/ports`, which reserves one free port for each name in the `ports` setting. It builds on the [lock note](2026-12-28-folder-lock.md) and the [storage note](2026-12-28-storage-layout.md).

"Tested" and "probed once" mean what they do in the lock note. The temporary test is in commit `0b06f49` of pull request 18, and its output is in the logs of the CI jobs 161749809488 (macOS 26 on an Intel machine) and 161749809526 (Linux). Nothing would notice if a later system behaved differently from what was probed once.

## The reservation

- **One lock file for each number,** named after it, such as `23417`, in the folder that `PortsDir` gives. Every version of womm must use the same names and the same kind of lock. Whoever cannot lock the file tries another number, so a port that a run has reserved but not yet bound is skipped.
- **The lock comes before the test,** so womm never binds a port that another run has reserved, not even for an instant.
- **All or nothing.** If one name cannot have a port, the others are released before the error is returned.
- **One user only.** Another user on the same machine has a womm folder of their own, so the locks of the two do not exclude each other. Each still skips a port that is in use, and the random order makes the same choice at the same moment unlikely.
- **A port that cannot be tested,** or a lock file that cannot be opened, stops the run with an error. Skipping it would hide a problem that most likely affects every number.
- **Names** are checked only for repeats, because a repeated name would lose one of its ports. Their form is the business of the config and of `internal/runenv`.

## Which numbers

womm picks from its own range, 23000 to 23999, in random order. The other way was to bind port 0 and let the system pick.

- **The system's own range is where it takes ports for outgoing connections:** 32768 to 60999 on Linux and 49152 to 65535 on macOS, as both CI machines are set up. A port reserved there could go to any program that opens a connection before the check binds it. Below that range, only a program that asks for exactly that number can take it. A machine can be set up with a wider range. womm does not look, and the port is then no worse than one the system would have picked.
- **At most 1000 lock files,** all empty, are ever left behind, because lock files are never deleted and there is one for each number. With numbers from the system there could be tens of thousands.
- **1000 is enough:** each run needs a few. Every number is tried at most once, and after the last one womm stops with an error that says so.
- **Why there:** by default, no number from 1024 up needs a privilege on either system, and the ports that browsers refuse to open are all lower. A few of the numbers are registered to products that are rarely met, and like any port in use they are skipped if one is running.
- **Random order** keeps runs that start together from trying the same numbers one after another. It also makes it unlikely that a run gets the ports of the one before, which something left over from that run could still be using.

## What counts as free

womm binds the port on every address and closes it again, four times: TCP and UDP, each over IPv4 and over IPv6. All four must succeed.

- **Without `SO_REUSEADDR`.** Such a bind on every address was refused for each way a socket of the same protocol and address family can hold the port: on every address or only on loopback, with and without `SO_REUSEADDR` (tested), and for the ports of an open connection (tested) and of one in `TIME_WAIT` (probed once).
- **Go's `net.Listen` sets `SO_REUSEADDR`,** so it is not a good enough test. With the option, both systems allowed the bind on a port in `TIME_WAIT`, or with a connection still open whose server had stopped listening (probed once). Linux also allowed it when the other socket had the option and was not listening yet. macOS allowed it even beside a server that was listening, as long as one of the two used every address and the other only loopback.
- **A port in `TIME_WAIT` is skipped,** although a server that sets the option could use it. One that does not set it could not, and there are plenty of other numbers.
- **IPv6 has a test of its own,** limited to IPv6. On both systems a socket limited to one family leaves the port free for the other. One socket for both would not do, because macOS allowed it while another held the port over IPv4 (probed once).
- **UDP as well as TCP,** since a project may name a port for either and the two do not affect each other.
- **Without IPv6** the system refuses to make the socket, and womm goes by IPv4 alone. This was run on a Linux machine without IPv6. The CI machines have it.
- **womm binds and never listens.** A firewall on macOS can ask the user about a program that listens. A socket that only bound a port also leaves nothing in `TIME_WAIT`, so a server can bind it at once in every way (tested).
- **No copy of the socket:** Go starts no process while womm has it open, so no command can inherit it and keep the port in use. No test covers this.

## For the pull requests that follow

- **A program that takes the port after the reservation does not always cause a failure.** The plan says it does. On macOS, a server that sets `SO_REUSEADDR` and binds every address can start although another program listens on the same port on loopback only, and a request to `127.0.0.1` may then reach the other program. The bind was probed once, and the request was not tried. On both systems the same can happen when one of the two uses only IPv4 and the other only IPv6. A check would have to accept the answers of a stranger to pass wrongly, and the stranger would have to ask for exactly that number. womm cannot prevent it, because it cannot hold the port and let the check bind it. The documentation should say so.
- **Two checks that use one port in turn:** the first can leave it in `TIME_WAIT`, and the second can then bind it only with `SO_REUSEADDR`, which most servers set.
- **Exit codes:** the engine maps every error from `Reserve` to 4. A failure of `Release` is a warning, as for the folder's lock.
- **After a hard kill** the ports are free to reserve, but commands of the dead run may still be running. A port that one of them has bound is skipped. One that it is about to bind is not noticed.
- **`womm clean`** must leave the ports folder and its files alone, as the lock note says.
