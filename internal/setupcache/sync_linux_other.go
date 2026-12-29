//go:build linux && !amd64

package setupcache

import "syscall"

// syncfs is missing for some architectures, and womm does not build for those.
const syncfs = syscall.SYS_SYNCFS
