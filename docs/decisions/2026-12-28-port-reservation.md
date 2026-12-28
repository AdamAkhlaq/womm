# Port reservation

28 December 2026

These choices add to section 7 of the [build plan](../plan.md). None of them changes a decision in it. They describe `internal/ports`, which reserves one free port for each name in the `ports` setting. It builds on the [lock note](2026-12-28-folder-lock.md) and the [storage note](2026-12-28-storage-layout.md).

"Tested" and "probed once" mean what they do in the lock note. Nothing would notice if a later system behaved differently from what was probed once. The temporary tests are in two commits of pull request 18, and their output is in the logs of the CI jobs, on macOS 26 on an Intel machine and on Linux:

- **Which binds are allowed** beside a socket that holds the port: commit `0b06f49`, jobs 161749809488 (macOS) and 161749809526 (Linux).
- **Which of two servers answers** when both listen on one port: commit `04e3fc5`, jobs 161805444614 (macOS) and 161805444377 (Linux).

## The reservation

- **One lock file for each number,** named after it, such as `23417`, in the folder that `PortsDir` gives. Every version of womm must use the same names and the same kind of lock. Whoever cannot lock the file tries another number, so a port that a run has reserved but not yet bound is skipped.
- **The lock comes before the test,** so womm never binds a port that another run by the same user has reserved, not even for an instant. The womm of another user can, for the instant of its own test, because it does not see the lock.
- **All or nothing.** If one name cannot have a port, the others are released before the error is returned.
- **One user only.** Another user on the same machine has a womm folder of their own, so the locks of the two do not exclude each other. Each still skips a port that is in use, and the random order makes the same choice at the same moment unlikely.
- **A port that cannot be tested,** or a lock file that cannot be opened, stops the run with an error. Skipping it would hide a problem that most likely affects every number.
- **Names** are checked only for repeats, because a repeated name would lose one of its ports. Their form is the business of the config and of `internal/runenv`.

## Which numbers

womm picks from its own range, 23000 to 23999, in random order. The other way was to bind port 0 and let the system pick.

- **The system's own range is where it takes ports for outgoing connections:** 32768 to 60999 on Linux and 49152 to 65535 on macOS, as both CI machines are set up. A port reserved there could go to any program that opens a connection before the check binds it. Below that range, only a program that asks for exactly that number can take it. A machine can be set up with a wider range. womm does not look, and the port is then no worse than one the system would have picked.
- **At most 1000 lock files,** all empty, are ever left behind, because lock files are never deleted and there is one for each number. With numbers from the system there could be tens of thousands.
- **1000 is enough:** each run needs a few. Every number is tried at most once, and after the last one womm stops with an error that says so.
- **Why there:** by default, no number from 1024 up needs a privilege on either system, and the ports that browsers refuse to open are all lower. Some of the numbers are registered to other products, and more may be used without that. A number that such a program is using is skipped like any other port in use.
- **Random order** keeps runs that start together from trying the same numbers one after another. It also makes it unlikely that a run gets the ports of the one before, which something left over from that run could still be using.

## What counts as free

womm binds the port on every address and closes it again, four times: TCP and UDP, each over IPv4 and over IPv6. All four must succeed.

- **Without `SO_REUSEADDR`.** Such a bind on every address was refused for each way a socket of the same protocol and address family can hold the port: on every address or only on loopback, with and without `SO_REUSEADDR`, and on any other address of the machine (tested), and for the ports of an open connection (tested) and of one in `TIME_WAIT` (probed once).
- **Go's `net.Listen` sets `SO_REUSEADDR`,** so it is not a good enough test. With the option, both systems allowed the bind on a port in `TIME_WAIT`, or with a connection still open whose server had stopped listening. Linux also allowed it when the other socket had the option and was not listening yet. macOS allowed some binds even beside a server that was listening. The section "When two servers share a port" lists them. All of this was probed once.
- **A port in `TIME_WAIT` is skipped,** although a server that sets the option could use it. One that does not set it could not, and there are plenty of other numbers.
- **IPv6 has a test of its own,** limited to IPv6. On both systems a socket limited to one family leaves the port free for a socket limited to the other. One socket for both would not do, because macOS allowed it while another held the port on every IPv4 address (probed once).
- **UDP as well as TCP,** since a project may name a port for either and the two do not affect each other.
- **Without IPv6** the system refuses to make the socket, and womm goes by IPv4 alone. This was run on a Linux machine without IPv6. The CI machines have it.
- **womm binds and never listens.** A firewall on macOS can ask the user about a program that listens. A socket that only bound a port also leaves nothing in `TIME_WAIT`, so a server can bind it at once in every way (tested).
- **No copy of the socket:** Go starts no process while womm has it open, so no command can inherit it and keep the port in use (tested).

## When two servers share a port

womm cannot hold a port and let a check bind it, so another program can take it after the reservation. Section 7 of the plan says "that produces a failure, never a false pass". **That is not strictly true.** The check's server can sometimes start beside the other program, and the check's requests may then reach the wrong one.

**What a false pass needs,** all at once:

- a program that binds exactly that number, out of the 1000, after the reservation
- two addresses that can exist side by side
- a client in the check that reaches the other program's address
- a check that accepts the other program's answers

The second condition falls away for a check that carries on although its server could not start. Its requests then reach whatever else listens there, on any system.

**Who that program would be:** hardly one that picked the number by chance. The likely ones were given it: another check of the same run that lacks a `needs`, a container that an earlier check left behind, or a command that outlived a killed run. Those are also the ones whose answers a check would most likely accept.

**Which pairs can exist** over TCP, when the first server is listening. UDP follows below. The table shows where the second one could bind, with and without `SO_REUSEADDR` (probed once). "With the option" means that it was refused without it:

| First server | Second server on Linux | Second server on macOS |
|---|---|---|
| Every IPv4 address | IPv6 only | IPv6 only. Both families on every address. `127.0.0.1` with the option |
| `127.0.0.1` | IPv6 only | IPv6 only. Every IPv4 address with the option. Both families on every address with the option |
| Every IPv6 address, IPv6 only | IPv4 only | IPv4 only. `::1` with the option |
| `::1` | IPv4 only | IPv4 only. Every IPv6 address with the option, alone or with IPv4 |
| Both families on every address | None | `127.0.0.1` or `::1` with the option |

- **The commonest pair on macOS** is a server started the usual Go or Node way, for both families on every address, beside a program on `0.0.0.0`. It starts without any warning, and the other program answered every request to `127.0.0.1`, while the check's server answered those to `::1` (probed once). Linux refused this pair.
- **Who answers:** in the pairs that were tried without `SO_REUSEPORT`, always the server whose own address is closest to the one that was asked for. With another program on `127.0.0.1` and the check's server on every address, that program answered all 40 requests to `127.0.0.1` on macOS. With the other program on every IPv4 address and the check's server on IPv6 only, both systems sent `127.0.0.1` to the program and `::1` to the check's server (probed once).
- **With `SO_REUSEPORT` on both servers,** they can even share the same address, on both systems. For two servers on `127.0.0.1`, Linux divided 40 requests 19 to 21, and macOS sent all of them to the one that started last. For two on every IPv4 address, Linux divided them equally and macOS sent all to the one that started first. With the other program on `127.0.0.1` and the check's server on every IPv4 address, the program answered all 40 on both. All of this was probed once, with both servers run by one user. A quick trial on another Linux machine refused the second server when it belonged to another user.

**Over UDP** nothing listens, so a bound socket is all there is (probed once):

- **On macOS,** the same pairs can exist as in the table.
- **On Linux,** they are also the same unless both sockets set `SO_REUSEADDR`. If both do, every pair can exist, even two sockets on the same address. In a quick trial on another Linux machine, with 40 datagrams sent to `127.0.0.1`, the socket on `127.0.0.1` got all of them when the other was on every address. When both had the same address, the one that was bound last got all of them.
- **For a check that uses UDP,** `SO_REUSEADDR` on Linux is therefore as risky as `SO_REUSEPORT`: its server can start on a port that another program uses, on the very same address, and either of the two may get the datagrams. Such a server should set neither option. The bind then fails if another socket holds the same address.

## For the pull requests that follow

- **The documentation should advise** that a check makes its server listen on one explicit address, normally `127.0.0.1`, and sends its requests to that same address and not to `localhost`, which can mean either family. In every pair that was tried without `SO_REUSEPORT`, a server on `127.0.0.1` then either failed to start or answered the requests itself. The advice does not help against `SO_REUSEPORT`, nor over UDP on Linux when both servers set `SO_REUSEADDR`. The check must also fail if its server does not start.
- **A missing `needs`** between two checks that use one port may not show up as "address in use". On both systems that is so when one server uses only IPv4 and the other only IPv6, for example `127.0.0.1` and `::1`. On macOS it is so for the other pairs in the table as well.
- **Two checks that use one port in turn:** the first can leave it in `TIME_WAIT`, and the second can then bind it only with `SO_REUSEADDR`, which most servers set.
- **Exit codes:** the engine maps every error from `Reserve` to 4. A failure of `Release` is a warning, as for the folder's lock.
- **After a hard kill** the ports are free to reserve, but commands of the dead run may still be running. A port that one of them has bound is skipped. One that it is about to bind is not noticed.
- **`womm clean`** must leave the ports folder and its files alone, as the lock note says.
