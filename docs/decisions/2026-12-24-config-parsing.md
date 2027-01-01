# Config parsing

24 December 2026

These choices add to section 6 of the [build plan](../plan.md). None of them changes a decision in it.

- **YAML library:** `go.yaml.in/yaml/v4`, maintained by the YAML organisation. The long-used `gopkg.in/yaml.v3` is archived and marked unmaintained by its author. Version 3 under the new import path receives security fixes only. `github.com/goccy/go-yaml` is a sound alternative, but its last commit was in April 2026. Version 4 has no dependencies of its own and gives womm every node with its position, tag, anchor and alias. womm reads those nodes itself, so the strictness and the wording of errors do not depend on the library's rules for filling in Go types.
- **Durations:** a whole number above zero with no leading zero, followed at once by one unit: `s`, `m` or `h`. `90m` is accepted, while `1h30m`, `1.5h`, `1d`, `20 m` and `020m` are not. `max_age` also accepts `0`, with no unit, and `0s` is refused. A `timeout` may not be zero.
- **Numbers and booleans:** a number is written in plain digits, and a boolean is exactly `true` or `false`. Quotes make either of them text, which is an error. Other spellings that YAML allows, such as `0x10`, `1_000` and `True`, are refused.
- **Text:** a value YAML reads as a number, a boolean or a date is an error where text is expected, and the message says to quote it. This includes the values in `env.set`.
- **Settings with no value:** `base:` with nothing after it is an error, and so is blank text. The one exception is a value in `env.set`, which may be `""`. An empty list is accepted and kept distinct from a list that is not there.
- **Required settings:** a check with no `name` or `run`, or a `setup` with no `run`, is an error when the file is parsed. A command that is missing must never reach `sh -c`, where an empty command succeeds.
- **Commands that hold only comments:** `run`, `setup.run` and each entry in `before`, `after` and `versions` are refused when every line is blank or starts with `#`. The shell would do nothing and succeed, so a commented-out check would pass. womm does not try to recognise any other command that does nothing, such as `true`.
- **Unquoted text on several lines:** refused for every setting. YAML joins the lines with spaces, so `run: echo done` with `pnpm test` indented below it would only print `done pnpm test`. Quoted text and blocks that start with `|` or `>` are accepted, because they say how their lines are joined.
- **Merge keys:** `<<` is refused, like the aliases it exists to use.
- **Directives:** any line that starts with `%` is refused, which covers `%YAML` and `%TAG`.
- **Encoding:** the file must be UTF-8. One byte order mark at the start is ignored, and one anywhere else is refused.
- **Line breaks:** only a line feed, or a carriage return and a line feed, may end a line. A lone carriage return, U+0085, U+2028 and U+2029 are refused anywhere in the file. The YAML library treats them as line breaks and most editors do not, so a live setting could look like part of a comment.
- **Size:** a file larger than 256 KiB is refused before it is read as YAML.
- **Reporting:** every problem in the file's settings is reported in one run, each as `womm.yml:line:column: message`. A YAML syntax error, or an alias with no anchor such as an unquoted `**/*.go`, stops the reading, so it hides any problem that is not a syntax error until it is fixed.

## For the pull requests that follow

- **Validation runs inside `Parse`,** on the YAML nodes, so its errors carry a line and a column. There will be no separate step that takes a `Config`, and `Config` does not hold positions.
- **`version` and `requires` are judged first,** before unknown settings are reported. A file written for a newer womm then gets an error that says which womm is needed, not one that says to remove a setting.
- **Validation still owed** a rule for `files: []`, which must not come to mean that a check depends on nothing, and a rule for valid variable names in `env`. It [has both](2026-12-24-config-validation.md) now. `max_age: "0"` is accepted in quotes, as every other duration is.
- **Licence notices:** the YAML library is under the Apache 2.0 licence, with some files under MIT, and comes with a `NOTICE` file. Release downloads must carry its licence text and notices. The release work in milestone 6 owes this.
