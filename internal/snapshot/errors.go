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
	// ErrUnreadable means that something of the commit is there but git could not
	// read it.
	ErrUnreadable = errors.New("git could not read all that it needs from the project. Correct what git reports and try again. If an object is damaged, `git fsck` in the project says more")
	// ErrIncompleteCommit means that the project lacks files or folders of the
	// commit.
	ErrIncompleteCommit = errors.New("the project does not hold everything in this commit, and womm never fetches into a project. If it is a partial clone, made with --filter, run `git fetch --refetch --no-filter origin` in it to get the rest. If it is not, it is damaged, and `git fsck` says how. Then try again")
	// ErrNotBranchName means that a base is not the name of a branch.
	ErrNotBranchName = errors.New(`a base must be the name of a branch, without anything before it, such as "main". It cannot be a commit hash or a tag. Correct it and try again`)
	// ErrNoSuchBranch means that origin does not have the base branch.
	ErrNoSuchBranch = errors.New("origin has no branch of this name. It may have been renamed or deleted, or never pushed. Set the base to a branch that origin has, or use --base none to test the commit exactly as it is")
	// ErrBranchNotCommit means that the base branch exists on origin and leads to a
	// folder or a file.
	ErrBranchNotCommit = errors.New("the branch on origin does not lead to a commit, so there is nothing to merge into. Correct the branch there, set the base to another one, or use --base none to test the commit exactly as it is")
	// ErrNoBase means that the base branch could not be fetched and the project
	// has no copy of it.
	ErrNoBase = errors.New("womm could not fetch this base from origin, and the project has no usable copy of it from an earlier fetch. Correct the problem below and try again, or use --base none to test the commit exactly as it is")
	// ErrConflict means that a commit cannot be merged into its base without a
	// person's help.
	ErrConflict = errors.New("the branch conflicts with its base, so there is no merge result to test. Update the branch: run `git fetch origin`, then `git merge origin/` followed by the name of the base branch, correct the conflicts and commit. Then try again")
	// ErrNoSharedHistory means that a commit and its base have no common ancestor,
	// or that the project is too shallow to find it.
	ErrNoSharedHistory = errors.New("git cannot find the history that both have in common, so it cannot merge them. If the project is a shallow clone, made with --depth, run `git fetch --unshallow origin` in it and try again. Otherwise check that the base is the right one, or use --base none to test the commit exactly as it is")
	// ErrNotTakenIn means that git could not take in the working files.
	ErrNotTakenIn = errors.New("git could not take in the working files as they are. Correct what git reports, or have git ignore the file, and try again. If git says that it cannot find or open a file that something else removed meanwhile, wait until nothing writes to the files and try again. If git says that a clean filter failed, `git config --show-origin --get-regexp ^filter` shows its command and where it is set. A program set as `filter.<name>.process` that can only smudge counts as failed too: let it answer for clean, or set it as `filter.<name>.smudge` instead. womm stops there even if git itself would store the file unfiltered")
	// ErrFilesChanged means that the working files changed while git took them in.
	ErrFilesChanged = errors.New("this file changed, appeared or went away while womm was reading the working files, so what womm read is not what is there now. Wait until nothing writes to them, such as an editor or a build, or have git ignore what is written, and try again")
	// ErrLostIndex means that git has lost part of the project's index.
	ErrLostIndex = errors.New("the project's index, in which git lists the tracked files, is split in two and has lost its larger part. Git has a fault that causes this when `index.skipHash`, which `feature.manyFiles` turns on, meets `core.splitIndex`. Run `git config index.skipHash false` and then `git read-tree HEAD`, which keeps your files and forgets only what was staged. Then try again")
	// ErrLFSFile means that git had to read a file that belongs to Git LFS.
	ErrLFSFile = errors.New("a working file belongs to Git LFS, as the attribute `filter=lfs` says, and womm cannot test such files. Take `filter=lfs` off its line in .gitattributes, so that git itself stores the file, and try again. If the repository needs Git LFS, run its checks in cloud CI instead")
	// ErrNestedRepository means that an untracked folder is a repository of its
	// own.
	ErrNestedRepository = errors.New("this untracked folder is a git repository of its own, so git would record which commit it is at and not its files. If the checks do not need it, add it to .gitignore, or to .git/info/exclude to ignore it only here. If they do, add its files without its .git. Then try again")

	errNoOrigin       = errors.New("the project has no remote called origin with an address. Add one with `git remote add origin` and the address")
	errNoFolder       = errors.New("womm could not make the folder that it fetches in. Make sure that you may write where it lies and that the disk is not full, then try again")
	errShallow        = errors.New("the project is a shallow clone, made with --depth, and lacks history that origin takes it to have. Run `git fetch --unshallow origin` in it and try again")
	errNothingFetched = errors.New("git fetched nothing and reported no error. That happens when origin is itself a shallow clone, in which case run `git fetch --unshallow` there")
	errIncompleteTip  = errors.New("the project lacks some files of the commit, so origin did not send them. If the project is a partial clone, made with --filter, run `git fetch --refetch --no-filter origin` in it. If it is not, run `git fetch origin` in it. Then try again")
)

// chainAdvice goes with git's own words when it did not find an object, because
// it may have stopped looking. Do not add -d to the command: that would remove
// work which nothing refers to any more, such as a dropped stash.
const chainAdvice = "If this says that alternates are nested too deep, the project borrows objects through too many other clones. If other clones borrow from this project, run `git repack -a` in them first, or they can lose work. Then run `git repack -a` in the project to give it copies of its own. Only when that has succeeded, remove the file that `git rev-parse --git-path objects/info/alternates` names there, and try again"
