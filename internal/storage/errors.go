package storage

import "errors"

var (
	// ErrNoCacheDir means that the environment does not say where the user's
	// cache folder is.
	ErrNoCacheDir = errors.New("womm could not tell where your cache folder is, and it keeps its files there. Set HOME, and XDG_CACHE_HOME if you use it, to an absolute path and try again")
	// ErrInsideProject means that womm's folder is, or would be, inside the
	// project's working tree or its git directory.
	ErrInsideProject = errors.New("womm's folder would be inside the project, where a check could pass by finding the project's own files. Move the project to a folder that does not hold your cache folder, or on Linux set XDG_CACHE_HOME to a folder outside the project, and try again")
	// ErrSymbolicLink means that womm's folder is a symbolic link.
	ErrSymbolicLink = errors.New("womm's folder is a symbolic link, so its files would be kept somewhere else. Remove the link and try again, and womm will make a real folder")
	// ErrNotFolder means that something other than a folder is where womm's
	// folder should be.
	ErrNotFolder = errors.New("this is where womm's folder should be, but it is not a folder. Move it away and try again")
	// ErrOtherOwner means that womm's folder belongs to another user.
	ErrOtherOwner = errors.New("womm's folder belongs to another user. If you ran womm with sudo, run it without. If you did so earlier, remove the folder with sudo and try again")
	// ErrOpenToOthers means that the mode of womm's folder lets other users read
	// or change what is in it.
	ErrOpenToOthers = errors.New("other users may be able to read or change womm's folder, which holds full logs and decides which checks are skipped. Remove the folder and try again, and womm will make a private one")
)
