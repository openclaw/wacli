# help

Run `wacli --help` for the command list. Use `help` or `--help` at any level to see the relevant flags and subcommands.

```bash
wacli help send
wacli send text --help
wacli groups participants add --help
```

A standalone `--help` or `-h` anywhere before `--` shows help and exits successfully, even after a flag that needs a value. For example, `wacli messages export --output -h` shows export help and leaves files untouched.

Supply a nonblank value for each option that takes one and for each positional argument. Omit optional flags to use their defaults. For example, omit `--chat` to export all chats and `--output` to write to stdout. Blank values stop the command with exit code 1. So does an extra word on a command that takes no arguments, such as `wacli messages list JID` instead of `--chat JID`.

You can pass negative numbers and text starting with a dash directly, as in `--latitude -33.8` and `--message "- milk"`. If the value matches a registered flag or looks like a long option, use `=` to pass it literally, as in `--message=--help` or `--output=-h`. This keeps a typo like `--jsn` from becoming a filename. Put positional arguments that look like flags after `--`, as in `wacli messages search -- -h`.

A literal empty string still clears a reaction (`send react --reaction ""`), removes a forwarded caption (`messages forward --caption ""`), clears a group description (`groups topic --text ""` or `groups description --text ""`), or omits the pin label (`send location --name ""`).

Use `wacli docs` for the hosted documentation URL.
