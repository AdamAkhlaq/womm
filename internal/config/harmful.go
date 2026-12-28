package config

const (
	setInCommand     = "Remove it. If one command needs it, set it in that command"
	setPathInCommand = setInCommand + ", to a path inside the clean copy"
	setNewReferences = setInCommand + `, to the name of a format, such as "reftable"`
	setReferences    = setInCommand + `, to the name of the format that its repository already has, such as "files"`
	setObjects       = setInCommand + `, to the name of a format, such as "files"`
	loadInScript     = "Remove it, and load a file of the project in the scripts that need it"

	otherRepository = "git would use the repository it names instead of the clean copy"
	otherObjects    = "git would use stored files and commits from outside the clean copy"
	otherReferences = "git could use other branches and tags than the clean copy's"
	otherHistory    = "git could show another history than the clean copy has"
	newReferences   = "a repository that a command creates could keep its branches and tags outside the clean copy"
	newObjects      = "a repository that a command creates could keep its files and commits outside the clean copy"

	otherMeaning = "it can make bash read a command differently from how it is written"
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
	"GIT_DIR":                           {otherRepository, setPathInCommand},
	"GIT_COMMON_DIR":                    {otherRepository, setPathInCommand},
	"GIT_CONFIG":                        {"git config would read and write the file it names instead of the clean copy's settings", setPathInCommand},
	"GIT_WORK_TREE":                     {"git would read and write files in the folder it names instead of the clean copy", setPathInCommand},
	"GIT_IMPLICIT_WORK_TREE":            {"git could treat the clean copy as a repository without files", setInCommand},
	"GIT_PREFIX":                        {"a script written for git could look for files in the wrong folder", setInCommand},
	"GIT_INDEX_FILE":                    {"git would use the index it names instead of the clean copy's", setPathInCommand},
	"GIT_OBJECT_DIRECTORY":              {otherObjects, setPathInCommand},
	"GIT_ALTERNATE_OBJECT_DIRECTORIES":  {otherObjects, setPathInCommand},
	"GIT_OBJECT_STORAGE_FORMAT":         {otherObjects, setObjects},
	"GIT_NAMESPACE":                     {otherReferences, setInCommand},
	"GIT_REF_STORAGE_FORMAT":            {otherReferences, setReferences},
	"GIT_REFERENCE_BACKEND":             {otherReferences, setReferences},
	"GIT_DEFAULT_REF_STORAGE_FORMAT":    {newReferences, setNewReferences},
	"GIT_DEFAULT_REF_FORMAT":            {newReferences, setNewReferences},
	"GIT_DEFAULT_OBJECT_STORAGE_FORMAT": {newObjects, setObjects},
	"GIT_SHALLOW_FILE":                  {otherHistory, setPathInCommand},
	"GIT_GRAFT_FILE":                    {otherHistory, setPathInCommand},
	"GIT_REPLACE_REF_BASE":              {otherHistory, setInCommand},

	"CDPATH":      {`"cd" could enter a folder outside the clean copy`, `Remove it, and write the path after "cd" from the folder the command runs in, such as "cd packages/api"`},
	"OLDPWD":      {`"cd -" could enter a folder outside the clean copy`, `Remove it, and name the folder after "cd", from the folder the command runs in, such as "cd packages/api"`},
	"TMOUT":       {"bash would stop waiting for input after the time it gives, and a check that reads slow output could end early and pass", `Remove it, and use "read -t" in a bash script to limit one wait`},
	"SHELLOPTS":   {"it can make bash skip every command and still report success", `Remove it, and use "set" in the command to change an option`},
	"BASHOPTS":    {otherMeaning, `Remove it, and use "shopt" in a bash script to change an option`},
	"BASH_ENV":    {"bash would run the file it names before each script, and that file can end the script early", loadInScript},
	"BASH_COMPAT": {otherMeaning, "Remove it, and set it inside the bash script that needs it"},
	"ZDOTDIR":     {"zsh would run the start-up files in the folder it names before each script, and they can end the script early", loadInScript},
}
