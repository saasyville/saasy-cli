# Testing internal/charter

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- The rows of `TestACredentialsFolderSessionsCouldReachIsRefused` of a home folder in other letters run only on a disk that does not mind the case of a name, as macOS's does by default.
- The row of `TestWhatADraftMayHold` of a name that is not UTF-8 runs on Linux alone: macOS's disk refuses to make such a name (`illegal byte sequence`, `EILSEQ`), and the row skips there. On a Linux machine, `go test -run 'TestWhatADraftMayHold' -v ./internal/charter/` runs it, with no build tag.
- `TestTheLaunchLineQuotesAnyFolderAShellReadsBack` starts `bash --norc --noprofile` and `zsh -f` where they are on the path, which a session allows, and reads by the documented rules alone where they are not.
