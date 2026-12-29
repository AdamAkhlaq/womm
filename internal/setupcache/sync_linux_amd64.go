package setupcache

// syncfs is the number of that system call. The table of Go's syscall package is
// frozen, and the one for this architecture is older than the call. Linux never
// changes the number of a system call.
const syncfs = 306
