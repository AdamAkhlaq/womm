package config

const (
	setInCommand = "Remove it. If one command needs it, set it in that command"

	otherRepository = "git would use the repository it names instead of the clean copy"
	otherObjects    = "git would use stored files and commits from outside the clean copy"
	otherReferences = "git could use other branches and tags than the clean copy's"
	otherHistory    = "git could show another history than the clean copy has"
)

// harm says what a variable would do to a command, and what to do instead of
// naming it in env.
type harm struct {
	effect string
	advice string
}

// harmfulVariables would point a check at something other than the clean copy,
// or stop a shell from running it as written. The decision note on refused
// environment names explains each one, and why others are allowed.
var harmfulVariables = map[string]harm{
	"GIT_DIR":                          {otherRepository, setInCommand},
	"GIT_COMMON_DIR":                   {otherRepository, setInCommand},
	"GIT_CONFIG":                       {"git config would read and write the file it names instead of the clean copy's settings", setInCommand},
	"GIT_WORK_TREE":                    {"git would read and write files in the folder it names instead of the clean copy", setInCommand},
	"GIT_IMPLICIT_WORK_TREE":           {"git could treat the clean copy as a repository without files", setInCommand},
	"GIT_PREFIX":                       {"a script written for git could look for files in the wrong folder", setInCommand},
	"GIT_INDEX_FILE":                   {"git would use the index it names instead of the clean copy's", setInCommand},
	"GIT_OBJECT_DIRECTORY":             {otherObjects, setInCommand},
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": {otherObjects, setInCommand},
	"GIT_OBJECT_STORAGE_FORMAT":        {otherObjects, setInCommand},
	"GIT_NAMESPACE":                    {otherReferences, setInCommand},
	"GIT_REF_STORAGE_FORMAT":           {otherReferences, setInCommand},
	"GIT_REFERENCE_BACKEND":            {otherReferences, setInCommand},
	"GIT_SHALLOW_FILE":                 {otherHistory, setInCommand},
	"GIT_GRAFT_FILE":                   {otherHistory, setInCommand},
	"GIT_REPLACE_REF_BASE":             {otherHistory, setInCommand},

	"CDPATH":    {`"cd" could enter a folder outside the clean copy`, `Remove it, and write the full path after "cd" where a command needs one`},
	"SHELLOPTS": {"it can make bash skip every command and still report success", `Remove it, and use "set" in the command to change an option`},
	"BASHOPTS":  {"it can make bash read a command differently from how it is written", `Remove it, and use "shopt" in a bash script to change an option`},
	"BASH_ENV":  {"bash would run the file it names before each script, and that file can end the script early", "Remove it, and load that file in the scripts that need it"},
}
