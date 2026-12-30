# Cleaning output

30 December 2026

These choices add to section 9 of the [build plan](../plan.md), "Before any output is posted". None of them changes a decision in the plan. They describe `internal/clean`, which makes output fit for a pull request comment. It takes values and returns values: it reads no file and knows nothing of GitHub's API.

**The package comes in three parts, and nothing may call it before the third is merged.** This is the first: which values are secrets, and which `copy` files cannot be cleaned. The second finds and removes the secrets. The third finds them in encoded forms and where output is cut, rewrites paths, and cuts and fences the output.

What leaves this package can be read by anybody if the repository is public. So every doubt is settled towards hiding too much, except where this note says otherwise.

## Which values are secrets

- **Every value of 8 characters or more,** from the `copy` files and the inherited variables. Characters that are not shown, such as a carriage return, do not count, and nor does a value of blanks alone.
- **Each line of a value of several lines** is a value too, because output is often indented or prefixed line by line. A line of fewer than 8 characters is then left alone, unless the whole value is printed as it is.
- **The user and the password in an address,** such as `postgres://user:password@host`, are values too, as written and decoded. Libraries print them on their own when they cannot connect. The user is included because some services take their token there. So an ordinary user name such as `postgres` will be replaced by `[DATABASE_URL]` too. A password may hold an `@`, so each `@` in the first 1,000 bytes is taken for its end.
- **The parts of a connection string** such as `Server=db;Password=...;` are values too, and what follows the first `=` in each.
- **Nothing else is taken apart.** A password inside a value that is JSON, in the query of an address or in another kind of connection string is only known together with the rest of the value.

## Which files are `KEY=value` lines

There is no one format. Shells and the libraries for each language disagree on escapes, on `$` and on where a value ends. So womm does not follow them one by one: a file with anything in it that they may replace or take out is not cleanable. What is left is a value that they can only end at different places, and each of those places is looked for. The one exception is `\n`, because private keys are written with it.

- **A name** starts with a letter or `_` and goes on with letters, digits, `_`, `.` and `-`. `export` may stand before it, and blanks round the `=`. Empty lines, comments, Windows line endings and a byte order mark at the start are fine.
- **A value without quotes** is looked for as written, up to each `#`, and as each of its words. A shell reads `A=1;B=2` and `export A=1 B=2` as several values, so the parts between `;` and what follows a `=` in them are looked for as well.
- **A value in quotes** of either kind is looked for without the quotes. It may have several lines. A `\n` in it is looked for as written, as a line break and as an `n`.
- **A value that was commented out** is looked for as well, as a value without quotes is, since it may still be in use somewhere. Other text in comments is not.
- **The file is not cleanable, and its name is returned,** if any line is something else, or if any of this is in it:
  - A quote that is never closed, or has anything but a blank and a comment after it. The same goes for a quoted value with a `KEY=value` line inside, which looks like a quote that was closed too late.
  - A quote anywhere in a value without quotes, except in a comment after it.
  - A backslash, except in a `\n` in quotes.
  - A `$` or a backquote, in quotes of either kind too. The program may then see a value that womm does not know.
  - More than 10 places in a value without quotes at which a comment can start.
  - A comment after a letter that is not ASCII, because go-envparse then loses a part of that letter. A comment as the first text after a byte order mark, which Node takes for a name.
  - A name with small and capital letters that has no value, or only a `=`. That can be the last line of a base64 text. The price is that `databaseUrl=` makes a file not cleanable.
  - A control character, or bytes that are not UTF-8.
- **The price** is that some ordinary files are not cleanable: those with a password hash such as `$2b$10$...`, JSON in double quotes with `\"`, a Windows path, `KEY=it's-x` or `A=$B`. Output of runs with such a file is held back.
- **From a file that is not cleanable** each line is still looked for, and what follows the first `:` or `=` on it, under the name of the file. That is for `comment.excerpts: always` and promises nothing. It is not done for a file over 1 MiB.
- **Of two names for one value** the first in the alphabet will be shown. The name of a file that is not cleanable is shown only if there is no other. Without that, the name would change from run to run.

## What is not a secret here

- **A secret that is in no `copy` file and no inherited variable.** A token that a test makes up, a bearer token in a recorded response or a key in an address stays as it is. The package does not guess at what looks like a secret. A guess would find some and give the impression that it finds all.
- **Values of fewer than 8 characters,** as the plan has it.
- **Quotes, comments and blanks that a loader keeps.** Docker, systemd, Java and django-environ can take the quotes, or a comment or blanks at the end of the line, as part of the value. `KEY="1234567"` then has nine characters there, but the secret in it has seven, so it is left alone.
- **A blank that is not ASCII** counts as a character. Of `abcdefg` with a no-break space after it, womm looks for all eight, and a loader that removes the space gives seven, which are left alone.
- **`~` at the start of a value or after a `:`,** which bash replaces by the home folder. The value is looked for as written only, since it is a path.
- **An empty value with blanks after its `=`.** Node then takes the start of the next line for the value. The value on that line is looked for as always, but its name is not a secret.
