package snapshot

import "errors"

var (
	// ErrUnusableStore means that something other than a sound store is where
	// womm keeps the project's snapshots.
	ErrUnusableStore = errors.New("womm keeps the project's snapshots here and cannot use what it found. Nothing here is needed between runs, so when no womm is running, remove it and try again, and womm will make a new one")
	// ErrNotFullHash means that a commit was named by something other than its
	// full hash.
	ErrNotFullHash = errors.New("this is not a full commit hash. Find the hash with `git rev-parse` and try again")
	// ErrUnknownCommit means that the project does not have the commit.
	ErrUnknownCommit = errors.New("the project does not have this commit. Check the hash, or fetch the commit, and try again")
	// ErrNotCommit means that the hash names a tag, a tree or a file.
	ErrNotCommit = errors.New("this hash does not name a commit. Use the hash of a commit and try again")
	// ErrUnreadable means that git reported a problem while it read the project's
	// objects, so nothing is certain about the commit.
	ErrUnreadable = errors.New("git could not read all that it needs from the project. Correct what git reports and try again. If an object is damaged, `git fsck` in the project says more. If the project borrows objects through too many other clones, `git repack -a -d` in it makes copies of its own, and its .git/objects/info/alternates can then be removed")
	// ErrIncompleteCommit means that the project lacks files or folders of the
	// commit.
	ErrIncompleteCommit = errors.New("the project does not hold everything in this commit, and womm never fetches into a project. If it is a partial clone, made with --filter, run `git fetch --refetch --no-filter origin` in it to get the rest. If it is not, it is damaged, and `git fsck` says how. Then try again")
)
